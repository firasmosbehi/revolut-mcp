package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

type DraftStatus string

const (
	DraftReserved DraftStatus = "reserved"
	DraftCreated  DraftStatus = "created"
	DraftFailed   DraftStatus = "failed"
	DraftUnknown  DraftStatus = "unknown"
	DraftDeleted  DraftStatus = "deleted"
	DraftGone     DraftStatus = "gone"
)

type LedgerDraft struct {
	ID, RevolutID, AccountID, CounterpartyID, ReceiverAccountID string
	Currency, Reference, ScheduleFor, RequestHash               string
	CreatedAt                                                   time.Time
	Amount                                                      decimal.Decimal
	Status                                                      DraftStatus
}

type Limits struct {
	MaxPerDay             decimal.Decimal
	CounterpartyMaxPerDay *decimal.Decimal // optional, same currency; nil = no extra cap
	MaxOpen               int
	// Orphans are unsent drafts at Revolut that carry our title but have no
	// ledger row (lost or replaced database). They use up open-draft slots.
	Orphans int
}

const migration2 = `
CREATE TABLE drafts (
  id TEXT PRIMARY KEY, revolut_id TEXT NOT NULL, account_id TEXT NOT NULL, counterparty_id TEXT NOT NULL,
  receiver_account_id TEXT NOT NULL, currency TEXT NOT NULL, reference TEXT NOT NULL, schedule_for TEXT NOT NULL,
  request_hash TEXT NOT NULL, created_at TEXT NOT NULL, amount TEXT NOT NULL, status TEXT NOT NULL
);
CREATE INDEX drafts_created_at ON drafts(created_at);
CREATE INDEX drafts_request_hash ON drafts(request_hash);
CREATE INDEX drafts_revolut_id ON drafts(revolut_id);`

const draftCols = `id,revolut_id,account_id,counterparty_id,receiver_account_id,currency,reference,schedule_for,request_hash,created_at,amount,status`

// DraftHash identifies a request; it is a hash of a JSON encoding so that no
// field delimiter can make two different requests collide.
func DraftHash(d LedgerDraft) string {
	b, _ := json.Marshal(struct {
		Account, Counterparty, Receiver, Amount, Currency, Reference, Schedule string
	}{d.AccountID, d.CounterpartyID, d.ReceiverAccountID, d.Amount.String(), d.Currency, d.Reference, d.ScheduleFor})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type scanner interface{ Scan(...any) error }

func scanDraft(r scanner) (LedgerDraft, error) {
	var d LedgerDraft
	var created, amt, st string
	if err := r.Scan(&d.ID, &d.RevolutID, &d.AccountID, &d.CounterpartyID, &d.ReceiverAccountID, &d.Currency,
		&d.Reference, &d.ScheduleFor, &d.RequestHash, &created, &amt, &st); err != nil {
		return d, err
	}
	var err error
	if d.CreatedAt, err = time.Parse(tsFormat, created); err != nil {
		return d, fmt.Errorf("parse draft created_at: %w", err)
	}
	if d.Amount, err = decimal.NewFromString(amt); err != nil {
		return d, fmt.Errorf("parse draft amount: %w", err)
	}
	d.Status = DraftStatus(st)
	return d, nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryDrafts(ctx context.Context, q queryer, where string, args ...any) ([]LedgerDraft, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+draftCols+` FROM drafts `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("query drafts: %w", err)
	}
	defer rows.Close()
	var out []LedgerDraft
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, fmt.Errorf("scan draft: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ReserveDraft atomically dedupes, checks the rolling-24h and open limits and
// inserts d as reserved. The transaction takes the write lock up front
// (_txlock=immediate), so concurrent callers, in this or another process,
// serialise and can never together exceed a cap. d.ID and d.CreatedAt are
// always set here.
func (s *Store) ReserveDraft(ctx context.Context, d LedgerDraft, lim Limits, now time.Time, dedupe time.Duration) (LedgerDraft, bool, error) {
	if !d.Amount.IsPositive() || d.AccountID == "" || d.CounterpartyID == "" || d.Currency == "" {
		return LedgerDraft{}, false, errors.New("reserve draft: need a positive amount, account, counterparty and currency")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LedgerDraft{}, false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if d.RequestHash == "" {
		d.RequestHash = DraftHash(d)
	}
	dup, err := queryDrafts(ctx, tx, `WHERE request_hash=? AND status IN ('reserved','created','unknown','gone') AND created_at > ?
		ORDER BY created_at DESC LIMIT 1`, d.RequestHash, fmtTS(now.Add(-dedupe)))
	if err != nil {
		return LedgerDraft{}, false, err
	}
	if len(dup) > 0 {
		return dup[0], true, nil
	}
	recent, err := queryDrafts(ctx, tx, `WHERE created_at > ? AND status IN ('reserved','created','unknown','gone')`, fmtTS(now.Add(-24*time.Hour)))
	if err != nil {
		return LedgerDraft{}, false, err
	}
	used, usedCP := decimal.Zero, decimal.Zero
	for _, r := range recent {
		if r.Currency == d.Currency {
			used = used.Add(r.Amount)
			if r.CounterpartyID == d.CounterpartyID {
				usedCP = usedCP.Add(r.Amount)
			}
		}
	}
	if c := lim.CounterpartyMaxPerDay; c != nil && usedCP.Add(d.Amount).GreaterThan(*c) {
		return LedgerDraft{}, false, fmt.Errorf("daily cap for this counterparty in %s reached: remaining budget %s, requested %s",
			d.Currency, decimal.Max(c.Sub(usedCP), decimal.Zero), d.Amount)
	}
	var open int // open drafts count regardless of age
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE status IN ('reserved','created','unknown')`).Scan(&open); err != nil {
		return LedgerDraft{}, false, fmt.Errorf("count open drafts: %w", err)
	}
	if left := lim.MaxPerDay.Sub(used); used.Add(d.Amount).GreaterThan(lim.MaxPerDay) {
		if left.IsNegative() {
			left = decimal.Zero
		}
		return LedgerDraft{}, false, fmt.Errorf("daily cap for %s reached: remaining budget %s, requested %s", d.Currency, left, d.Amount)
	}
	if open+lim.Orphans >= lim.MaxOpen {
		return LedgerDraft{}, false, fmt.Errorf("open draft limit reached: %d open of %d allowed (remaining 0), %d of them unsent revolut-mcp drafts missing from the local ledger",
			open+lim.Orphans, lim.MaxOpen, lim.Orphans)
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return LedgerDraft{}, false, fmt.Errorf("generate id: %w", err)
	}
	d.ID, d.CreatedAt, d.Status, d.RevolutID = hex.EncodeToString(id[:]), now.UTC(), DraftReserved, ""
	if _, err := tx.ExecContext(ctx, `INSERT INTO drafts (`+draftCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, "", d.AccountID, d.CounterpartyID, d.ReceiverAccountID, d.Currency, d.Reference, d.ScheduleFor,
		d.RequestHash, fmtTS(d.CreatedAt), d.Amount.String(), string(d.Status)); err != nil {
		return LedgerDraft{}, false, fmt.Errorf("insert draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return LedgerDraft{}, false, fmt.Errorf("commit: %w", err)
	}
	return d, false, nil
}

// update applies q, whose WHERE must hold the transition guard; zero rows
// means a missing id or a refused transition.
func (s *Store) update(ctx context.Context, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("update draft: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("update draft: ledger id not found or transition not allowed")
	}
	return nil
}

// MarkCreated is allowed from reserved, unknown, failed or gone: title
// resolution may recover a draft that Revolut did create. Repeating the same
// link is a no-op, and a gone row that already had a Revolut id can only get
// that id back. Each of these transitions only makes the limits stricter.
func (s *Store) MarkCreated(ctx context.Context, id, revolutID string) error {
	if revolutID == "" {
		return errors.New("mark created: empty revolut id")
	}
	return s.update(ctx, `UPDATE drafts SET status='created', revolut_id=? WHERE id=?
		AND (status IN ('reserved','unknown','failed') OR (status='gone' AND revolut_id IN ('',?))
		OR (status='created' AND revolut_id=?))`, revolutID, id, revolutID, revolutID)
}

// allowedFrom guards MarkStatus so a stale write can never free cap budget
// for a draft that may still exist at Revolut.
var allowedFrom = map[DraftStatus]string{
	DraftReserved: `'reserved'`,
	DraftFailed:   `'reserved','unknown'`,
	DraftUnknown:  `'reserved','created','unknown'`,
	DraftDeleted:  `'reserved','unknown','created'`,
	DraftGone:     `'unknown','created'`,
}

func (s *Store) MarkStatus(ctx context.Context, id string, st DraftStatus) error {
	from, ok := allowedFrom[st]
	if !ok { // created needs MarkCreated so a created row always has a Revolut id
		return fmt.Errorf("mark status: unsupported status %q", st)
	}
	return s.update(ctx, `UPDATE drafts SET status=? WHERE id=? AND status IN (`+from+`)`, string(st), id)
}

func (s *Store) one(ctx context.Context, col, v string) (LedgerDraft, bool, error) {
	ds, err := queryDrafts(ctx, s.db, `WHERE `+col+`=? LIMIT 1`, v) // col is a fixed literal from callers
	if err != nil || len(ds) == 0 {
		return LedgerDraft{}, false, err
	}
	return ds[0], true, nil
}

func (s *Store) GetDraft(ctx context.Context, ledgerID string) (LedgerDraft, bool, error) {
	return s.one(ctx, "id", ledgerID)
}

func (s *Store) GetDraftByRevolutID(ctx context.Context, revolutID string) (LedgerDraft, bool, error) {
	if revolutID == "" {
		return LedgerDraft{}, false, nil
	}
	return s.one(ctx, "revolut_id", revolutID)
}

func (s *Store) Unresolved(ctx context.Context) ([]LedgerDraft, error) {
	return queryDrafts(ctx, s.db, `WHERE status IN ('reserved','unknown') ORDER BY created_at`)
}

// ExpireUnresolved marks a row gone only if it is still unresolved. A row that
// another process has linked in the meantime is left alone, without error.
func (s *Store) ExpireUnresolved(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE drafts SET status='gone' WHERE id=? AND status IN ('reserved','unknown')`, id); err != nil {
		return fmt.Errorf("expire draft: %w", err)
	}
	return nil
}

// Relinkable lists rows without a live Revolut link whose draft could still
// turn up in Revolut's list.
func (s *Store) Relinkable(ctx context.Context) ([]LedgerDraft, error) {
	return queryDrafts(ctx, s.db, `WHERE status IN ('failed','gone') ORDER BY created_at`)
}

func (s *Store) OpenCreated(ctx context.Context) ([]LedgerDraft, error) {
	return queryDrafts(ctx, s.db, `WHERE status='created' ORDER BY created_at`)
}

func (s *Store) ListDrafts(ctx context.Context) ([]LedgerDraft, error) {
	return queryDrafts(ctx, s.db, `ORDER BY created_at DESC, id`)
}
