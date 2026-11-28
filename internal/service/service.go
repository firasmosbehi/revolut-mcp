// Package service holds the business logic between the Revolut client and
// the MCP handlers: date parsing, filtering, paging and output shaping.
package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/policy"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

// API is the subset of *revolut.Client the service needs (faked in tests).
type API interface {
	ListAccounts(ctx context.Context) ([]revolut.Account, error)
	ListTransactions(ctx context.Context, q revolut.TxQuery) ([]revolut.Transaction, error)
	GetTransaction(ctx context.Context, id string) (revolut.Transaction, error)
	ListCounterparties(ctx context.Context) ([]revolut.Counterparty, error)
	GetRate(ctx context.Context, from, to string, amount *decimal.Decimal) (revolut.Rate, error)
}

var _ API = (*revolut.Client)(nil)

const (
	defaultLimit = 100
	maxLimit     = 1000
	maxPages     = 20
	maxSpan      = 366 * 24 * time.Hour
)

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

type Service struct {
	api       API
	store     *store.Store
	exportDir string
	drafts    DraftsAPI
	policy    *policy.Policy
	now       func() time.Time // test clock; nil means time.Now
	createTO  time.Duration    // test override of draftTimeout; 0 means default
	rate      bucket
}

// New builds a service. A nil api means offline: only the local-database
// methods may be called.
func New(api API) *Service { return &Service{api: api} }

// Offline reports whether there is no Revolut API behind the service.
func (s *Service) Offline() bool { return s.api == nil }

type TxFilter struct {
	From, To, Account, Merchant, Counterparty, State string
	MinAmount, MaxAmount                             *decimal.Decimal
	Limit                                            int
}

// parseDate returns the UTC time and whether the input was date-only.
func parseDate(s string) (time.Time, bool, error) {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), true, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), false, nil
	}
	return time.Time{}, false, fmt.Errorf("invalid date %q: use YYYY-MM-DD or RFC 3339", s)
}

// ParseRange resolves from/to (empty = defaults: to=now, from=to-30d) to UTC.
func ParseRange(from, to string, now time.Time) (time.Time, time.Time, error) {
	var f, t time.Time
	var err error
	t = now.UTC()
	if to != "" {
		var dateOnly bool
		if t, dateOnly, err = parseDate(to); err != nil {
			return f, t, err
		}
		if dateOnly { // date-only "to" means the end of that day
			t = t.AddDate(0, 0, 1)
		}
	}
	f = t.AddDate(0, 0, -30)
	if from != "" {
		if f, _, err = parseDate(from); err != nil {
			return f, t, err
		}
	}
	if f.After(t) {
		return f, t, errors.New("from must be before to")
	}
	if t.Sub(f) > maxSpan {
		return f, t, errors.New("date range too long: maximum is 366 days")
	}
	return f, t, nil
}

func (s *Service) Accounts(ctx context.Context) ([]AccountView, error) {
	if err := s.throttle(); err != nil {
		return nil, err
	}
	return s.accounts(ctx)
}

func (s *Service) accounts(ctx context.Context) ([]AccountView, error) {
	as, err := s.api.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AccountView, 0, len(as))
	for _, a := range as {
		out = append(out, accountView(a))
	}
	return out, nil
}

func (s *Service) Counterparties(ctx context.Context) ([]CounterpartyView, error) {
	if err := s.throttle(); err != nil {
		return nil, err
	}
	cs, err := s.api.ListCounterparties(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CounterpartyView, 0, len(cs))
	for _, c := range cs {
		out = append(out, counterpartyView(c))
	}
	return out, nil
}

func (s *Service) Transaction(ctx context.Context, id string) (TxView, error) {
	if err := s.throttle(); err != nil {
		return TxView{}, err
	}
	if id == "" || len(id) > 64 {
		return TxView{}, errors.New("invalid transaction id: must be 1-64 characters")
	}
	t, err := s.api.GetTransaction(ctx, id)
	if err != nil {
		return TxView{}, err
	}
	return txView(t, ""), nil
}

func (s *Service) Rate(ctx context.Context, from, to, amount string) (RateView, error) {
	if err := s.throttle(); err != nil {
		return RateView{}, err
	}
	if !currencyRe.MatchString(from) || !currencyRe.MatchString(to) {
		return RateView{}, errors.New("currency codes must be 3 uppercase letters, e.g. USD")
	}
	var amt *decimal.Decimal
	if amount != "" {
		d, err := decimal.NewFromString(amount)
		if err != nil || !d.IsPositive() {
			return RateView{}, fmt.Errorf("invalid amount %q: must be a decimal greater than 0", amount)
		}
		amt = &d
	}
	r, err := s.api.GetRate(ctx, from, to, amt)
	if err != nil {
		return RateView{}, err
	}
	return RateView{
		FromAmount: r.From.Amount.String(), FromCurrency: r.From.Currency,
		ToAmount: r.To.Amount.String(), ToCurrency: r.To.Currency,
		Rate:      r.Rate.String(),
		FeeAmount: r.Fee.Amount.String(), FeeCurrency: r.Fee.Currency,
		RateDate: ts(r.RateDate),
	}, nil
}

func (f TxFilter) hasFilters() bool {
	return f.Merchant != "" || f.Counterparty != "" || f.State != "" || f.MinAmount != nil || f.MaxAmount != nil
}

func contains(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func (f TxFilter) match(v TxView, t revolut.Transaction) bool {
	if f.State != "" && !strings.EqualFold(v.State, f.State) {
		return false
	}
	if f.Merchant != "" && !contains(v.Merchant, f.Merchant) {
		return false
	}
	if f.Counterparty != "" && !contains(v.Counterparty, f.Counterparty) {
		return false
	}
	if f.MinAmount != nil || f.MaxAmount != nil {
		l := pickLeg(t, f.Account)
		if l == nil {
			return false
		}
		a := l.Amount.Abs()
		if f.MinAmount != nil && a.LessThan(*f.MinAmount) {
			return false
		}
		if f.MaxAmount != nil && a.GreaterThan(*f.MaxAmount) {
			return false
		}
	}
	return true
}

// Transactions returns matching transactions, newest first, paging backwards.
func (s *Service) Transactions(ctx context.Context, f TxFilter) ([]TxView, error) {
	if err := s.throttle(); err != nil {
		return nil, err
	}
	return s.transactions(ctx, f)
}

func (s *Service) transactions(ctx context.Context, f TxFilter) ([]TxView, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	from, to, err := ParseRange(f.From, f.To, time.Now())
	if err != nil {
		return nil, err
	}
	count := limit
	if f.hasFilters() {
		count = maxLimit
	}
	out := []TxView{}
	seen := map[string]bool{}
	for page := 0; page < maxPages && len(out) < limit; page++ {
		txs, err := s.api.ListTransactions(ctx, revolut.TxQuery{From: from, To: to, Account: f.Account, Count: count})
		if err != nil {
			return nil, err
		}
		added := false
		oldest := time.Time{}
		for _, t := range txs {
			if oldest.IsZero() || t.CreatedAt.Before(oldest) {
				oldest = t.CreatedAt
			}
			if seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			added = true
			v := txView(t, f.Account)
			if f.match(v, t) && len(out) < limit {
				out = append(out, v)
			}
		}
		if len(txs) < count || !added {
			break
		}
		// The client sends `to` truncated to whole seconds; round up so no
		// sub-second items are skipped. Dedupe by ID absorbs the overlap.
		to = oldest.Truncate(time.Second).Add(time.Second)
	}
	return out, nil
}
