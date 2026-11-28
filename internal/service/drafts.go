package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/policy"
	"github.com/firasmosbehi/revolut-mcp/internal/redact"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

// DraftsAPI is the draft-writer subset the service needs. It has no way to
// send, approve or edit a payment.
type DraftsAPI interface {
	CreatePaymentDraft(ctx context.Context, r revolut.PaymentDraftRequest) (string, error)
	DeletePaymentDraft(ctx context.Context, id string) error
	ListPaymentDrafts(ctx context.Context) ([]revolut.PaymentDraftInfo, error)
	GetPaymentDraft(ctx context.Context, id string) (revolut.PaymentDraftInfo, bool, error)
}

var _ DraftsAPI = (*revolut.DraftWriter)(nil)

const (
	titlePrefix    = "revolut-mcp "
	draftTimeout   = 45 * time.Second
	dedupeWindow   = 10 * time.Minute
	resolveGrace   = 2 * time.Minute
	nextStepOK     = "Open the Revolut Business app, review the draft and send it there. This assistant cannot send, approve or edit payments."
	nextStepUnsure = "The outcome is not known. Check the Revolut Business app for the draft before trying again."
)

var (
	errNoDrafts = errors.New("payment drafts not configured")
	ownTitleRe  = regexp.MustCompile(`^` + titlePrefix + `([0-9a-f]{16})$`)
	revIDRe     = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// WithDrafts enables the draft tools. It needs WithStore for the ledger.
func (s *Service) WithDrafts(api DraftsAPI, pol *policy.Policy) *Service {
	s.drafts, s.policy = api, pol
	return s
}

func (s *Service) DraftsEnabled() bool {
	return s.drafts != nil && s.policy != nil && s.store != nil
}

// detached is a context that survives caller cancellation, bounded by its own
// timeout (shortened in tests only for the create call).
func (s *Service) detached(ctx context.Context, create bool) (context.Context, context.CancelFunc) {
	d := draftTimeout
	if create && s.createTO > 0 {
		d = s.createTO
	}
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

type DraftPaymentInput struct {
	AccountID, CounterpartyID, Amount, Currency, Reference, ScheduleFor string
}

type DraftResult struct {
	DraftID      string `json:"draft_id"`
	LedgerID     string `json:"ledger_id"`
	Status       string `json:"status"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	Counterparty string `json:"counterparty"`
	ScheduleFor  string `json:"schedule_for,omitempty"`
	NextStep     string `json:"next_step"`
	Deduplicated bool   `json:"deduplicated"`
}

func (s *Service) draftResult(d store.LedgerDraft, status string, dedup bool) DraftResult {
	r := DraftResult{DraftID: d.RevolutID, LedgerID: d.ID, Status: status, Amount: d.Amount.String(), Currency: d.Currency,
		Counterparty: s.policy.Label(d.CounterpartyID), ScheduleFor: d.ScheduleFor, Deduplicated: dedup}
	switch status {
	case "created":
		r.NextStep = nextStepOK
	case "in_progress":
		r.NextStep = "A create for this exact draft is already in progress. Check the Revolut Business app before trying again."
	default:
		r.NextStep = nextStepUnsure
	}
	return r
}

// DraftPayment validates against the policy, reserves cap budget in the
// ledger, then creates a one-payment draft at Revolut. A person sends it.
func (s *Service) DraftPayment(ctx context.Context, in DraftPaymentInput, now time.Time) (DraftResult, error) {
	if !s.DraftsEnabled() {
		return DraftResult{}, errNoDrafts
	}
	if err := s.throttle(); err != nil {
		return DraftResult{}, err
	}
	amt, err := decimal.NewFromString(in.Amount)
	if err != nil {
		return DraftResult{}, fmt.Errorf("invalid amount %q: must be a decimal number", in.Amount)
	}
	req := policy.DraftRequest{AccountID: in.AccountID, CounterpartyID: in.CounterpartyID, Currency: in.Currency, Reference: in.Reference, Amount: amt}
	if in.ScheduleFor != "" {
		t, err := time.Parse("2006-01-02", in.ScheduleFor)
		if err != nil {
			return DraftResult{}, fmt.Errorf("invalid schedule_for %q: use YYYY-MM-DD", in.ScheduleFor)
		}
		req.ScheduleFor = &t
	}
	if err := s.policy.Validate(req, now); err != nil {
		return DraftResult{}, err
	}
	accts, err := s.accounts(ctx)
	if err != nil {
		return DraftResult{}, fmt.Errorf("check source account: %w", err)
	}
	ok := false
	for _, a := range accts {
		if a.ID == in.AccountID {
			if a.State != "active" {
				return DraftResult{}, errors.New("source account is not active")
			}
			if a.Currency != in.Currency {
				return DraftResult{}, fmt.Errorf("source account currency is %s; the payment currency must match (no implicit conversion)", a.Currency)
			}
			ok = true
		}
	}
	if !ok {
		return DraftResult{}, errors.New("source account not found")
	}
	listed, err := s.resolveUnresolved(ctx, s.clock())
	if err != nil {
		return DraftResult{}, fmt.Errorf("cannot verify existing drafts, nothing was created: %w", err)
	}
	var lim store.Limits
	lim.MaxPerDay, lim.MaxOpen = s.policy.Limits(in.Currency)
	if c, ok := s.policy.CounterpartyDayCap(in.CounterpartyID, in.Currency); ok {
		lim.CounterpartyMaxPerDay = &c
	}
	if lim.Orphans, err = s.orphans(ctx, listed); err != nil {
		return DraftResult{}, fmt.Errorf("cannot verify existing drafts, nothing was created: %w", err)
	}
	// Fresh clock: the network calls above may have taken a long time, and the
	// ledger windows and resolveGrace must see the real reservation time.
	reservedAt := s.clock()
	row, dedup, err := s.store.ReserveDraft(ctx, store.LedgerDraft{
		AccountID: in.AccountID, CounterpartyID: in.CounterpartyID, ReceiverAccountID: s.policy.ReceiverAccount(in.CounterpartyID),
		Currency: in.Currency, Reference: in.Reference, ScheduleFor: in.ScheduleFor, Amount: amt,
	}, lim, reservedAt, dedupeWindow)
	if err != nil {
		return DraftResult{}, err
	}
	if dedup {
		st := "created"
		switch {
		case row.Status == store.DraftUnknown || row.Status == store.DraftGone:
			st = "unknown"
		case row.Status == store.DraftReserved:
			st = "in_progress"
		}
		return s.draftResult(row, st, true), nil
	}

	// Detached from the caller: a cancelled request must not leave the ledger
	// at "reserved" or abandon a create that may already have happened.
	cctx, ccancel := s.detached(ctx, true)
	defer ccancel()
	id, err := s.drafts.CreatePaymentDraft(cctx, revolut.PaymentDraftRequest{
		Title: titlePrefix + row.ID, ScheduleFor: in.ScheduleFor,
		Payment: revolut.DraftPayment{AccountID: row.AccountID, CounterpartyID: row.CounterpartyID, ReceiverAccountID: row.ReceiverAccountID,
			Currency: row.Currency, Reference: row.Reference, Amount: row.Amount},
	})
	// Ledger updates get their own timer: the create may have used up its own.
	dctx, cancel := s.detached(ctx, false)
	defer cancel()
	if err != nil {
		if revolut.DraftOutcomeOf(err) {
			if merr := s.store.MarkStatus(dctx, row.ID, store.DraftFailed); merr != nil {
				return DraftResult{}, fmt.Errorf("%w (ledger update failed: %v)", err, merr)
			}
			return DraftResult{}, err
		}
		if merr := s.store.MarkStatus(dctx, row.ID, store.DraftUnknown); merr != nil {
			return DraftResult{}, fmt.Errorf("draft outcome unknown (%v); ledger update failed: %v; check the Revolut app", err, merr)
		}
		return DraftResult{}, fmt.Errorf("draft outcome unknown, check the Revolut Business app before retrying: %w", err)
	}
	if err := s.store.MarkCreated(dctx, row.ID, id); err != nil {
		return DraftResult{}, fmt.Errorf("draft %s was created but the ledger update failed: %w", id, err)
	}
	row.RevolutID = id
	return s.draftResult(row, "created", false), nil
}

// resolveUnresolved reconciles the ledger with Revolut's unsent API drafts and
// returns that list. Any error means the ledger could not be verified.
func (s *Service) resolveUnresolved(ctx context.Context, now time.Time) ([]revolut.PaymentDraftInfo, error) {
	list, err := s.drafts.ListPaymentDrafts(ctx)
	if err != nil {
		return nil, err
	}
	byTitle := map[string]string{}
	listed := map[string]bool{}
	for _, d := range list {
		listed[d.ID] = true
		byTitle[d.Title] = d.ID
	}
	unresolved, err := s.store.Unresolved(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range unresolved {
		if id, ok := byTitle[titlePrefix+r.ID]; ok && revIDRe.MatchString(id) {
			if err := s.store.MarkCreated(ctx, r.ID, id); err != nil {
				return nil, err
			}
		} else if now.Sub(r.CreatedAt) > resolveGrace {
			if err := s.store.ExpireUnresolved(ctx, r.ID); err != nil {
				return nil, err
			}
		}
	}
	// A draft can show up after we gave up on it (slow list). It exists, so
	// link it again.
	old, err := s.store.Relinkable(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range old {
		id, ok := byTitle[titlePrefix+r.ID]
		if ok && revIDRe.MatchString(id) && (r.RevolutID == "" || r.RevolutID == id) {
			if err := s.store.MarkCreated(ctx, r.ID, id); err != nil {
				return nil, err
			}
		}
	}
	created, err := s.store.OpenCreated(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range created {
		if listed[r.RevolutID] {
			continue
		}
		_, found, err := s.drafts.GetPaymentDraft(ctx, r.RevolutID)
		if err != nil {
			return nil, err
		}
		if !found {
			if err := s.store.MarkStatus(ctx, r.ID, store.DraftGone); err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}

// orphans counts listed drafts that carry this server's exact title but are not
// the draft any ledger row stands for: the row is missing (lost database), it
// belongs to another Revolut id, or an earlier listed draft already took it.
// Their amounts are not guessed; they only use open slots.
func (s *Service) orphans(ctx context.Context, listed []revolut.PaymentDraftInfo) (int, error) {
	n := 0
	claimed := map[string]bool{}
	for _, d := range listed {
		m := ownTitleRe.FindStringSubmatch(d.Title)
		if m == nil {
			continue
		}
		row, found, err := s.store.GetDraft(ctx, m[1])
		if err != nil {
			return 0, err
		}
		switch {
		case !found:
			n++
		case row.RevolutID == d.ID: // the tracked draft itself
		case row.RevolutID == "" && !claimed[row.ID] &&
			(row.Status == store.DraftReserved || row.Status == store.DraftUnknown):
			claimed[row.ID] = true // already counted as open by its row
		default:
			n++
		}
	}
	return n, nil
}

// PaymentDraftView is untrusted-text output: Title comes from Revolut.
type PaymentDraftView struct {
	ID                  string `json:"id"`
	Title               string `json:"title"`
	ScheduledFor        string `json:"scheduled_for"`
	Source              string `json:"source"`
	PaymentsCount       int    `json:"payments_count"`
	CreatedByThisServer bool   `json:"created_by_this_server"`
}

func (s *Service) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftView, error) {
	if !s.DraftsEnabled() {
		return nil, errNoDrafts
	}
	if err := s.throttle(); err != nil {
		return nil, err
	}
	list, err := s.resolveUnresolved(ctx, s.clock())
	if err != nil {
		return nil, err
	}
	own, err := s.store.OpenCreated(ctx)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, r := range own {
		mine[r.RevolutID] = true
	}
	out := make([]PaymentDraftView, 0, len(list))
	for _, d := range list {
		out = append(out, PaymentDraftView{ID: d.ID, Title: redact.CleanText(d.Title), ScheduledFor: redact.CleanText(d.ScheduledFor),
			Source: redact.CleanText(d.Source), PaymentsCount: d.PaymentsCount, CreatedByThisServer: mine[d.ID]})
	}
	return out, nil
}

// DeletePaymentDraft deletes only drafts this server created and still tracks
// as open. Human-made drafts are never touched.
func (s *Service) DeletePaymentDraft(ctx context.Context, revolutID string) error {
	if !s.DraftsEnabled() {
		return errNoDrafts
	}
	if err := s.throttle(); err != nil {
		return err
	}
	row, ok, err := s.store.GetDraftByRevolutID(ctx, revolutID)
	if err != nil {
		return err
	}
	if !ok || row.Status != store.DraftCreated {
		return errors.New("not a draft created by this server")
	}
	cctx, ccancel := s.detached(ctx, true)
	defer ccancel()
	err = s.drafts.DeletePaymentDraft(cctx, revolutID)
	dctx, cancel := s.detached(ctx, false)
	defer cancel()
	if err != nil {
		if revolut.IsNotFound(err) {
			if merr := s.store.MarkStatus(dctx, row.ID, store.DraftGone); merr != nil {
				return merr
			}
			return errors.New("the draft no longer exists at Revolut (it may already have been sent)")
		}
		return err
	}
	return s.store.MarkStatus(dctx, row.ID, store.DraftDeleted)
}
