package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/analysis"
	"github.com/firasmosbehi/revolut-mcp/internal/export"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

const (
	syncWindow    = 90 * 24 * time.Hour // few requests: full pages split further
	syncOverlap   = 3 * 24 * time.Hour
	syncMinWindow = time.Hour
	syncPageLimit = 1000
	defaultDays   = 365
	maxDays       = 366
)

var errNoStore = errors.New("local store not configured")

// WithStore enables sync and local analysis. exportDir receives CSV exports.
func (s *Service) WithStore(st *store.Store, exportDir string) *Service {
	s.store, s.exportDir = st, exportDir
	return s
}

type SyncOptions struct {
	Account string
	Days    int
}

type LocalFilter struct{ From, To, Account string }

func toStoreTx(v TxView, account string) (store.Tx, error) {
	amt, err := decimal.NewFromString(v.Amount)
	if err != nil {
		return store.Tx{}, fmt.Errorf("transaction %s: invalid amount: %w", v.ID, err)
	}
	fee := decimal.Zero
	if v.Fee != "" {
		if fee, err = decimal.NewFromString(v.Fee); err != nil {
			return store.Tx{}, fmt.Errorf("transaction %s: invalid fee: %w", v.ID, err)
		}
	}
	at, err := time.Parse(time.RFC3339, v.CreatedAt)
	if err != nil {
		return store.Tx{}, fmt.Errorf("transaction %s: invalid created_at: %w", v.ID, err)
	}
	return store.Tx{ID: v.ID, AccountID: account, Type: v.Type, State: v.State, CreatedAt: at.UTC(),
		Amount: amt, Currency: v.Currency, Fee: fee, Merchant: v.Merchant, Reference: v.Reference, Counterparty: v.Counterparty}, nil
}

// fetchWindow fetches [from, to]; a full page means possible truncation, so
// the window is halved until it is down to syncMinWindow.
func (s *Service) fetchWindow(ctx context.Context, account string, from, to time.Time) ([]TxView, error) {
	vs, err := s.transactions(ctx, TxFilter{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), Account: account, Limit: syncPageLimit})
	if err != nil {
		return nil, err
	}
	if len(vs) < syncPageLimit {
		return vs, nil
	}
	if to.Sub(from) <= syncMinWindow {
		return nil, fmt.Errorf("sync: %d or more transactions in one hour (%s), cannot fetch without truncation", syncPageLimit, from.Format(time.RFC3339))
	}
	mid := from.Add(to.Sub(from) / 2).Truncate(time.Second)
	a, err := s.fetchWindow(ctx, account, from, mid)
	if err != nil {
		return nil, err
	}
	b, err := s.fetchWindow(ctx, account, mid, to)
	if err != nil {
		return nil, err
	}
	return append(a, b...), nil
}

func (s *Service) syncAccount(ctx context.Context, id string, days int, now time.Time) (AccountSync, error) {
	res := AccountSync{AccountID: id}
	start := now.AddDate(0, 0, -days)
	cur, ok, err := s.store.SyncedThrough(ctx, id)
	if err != nil {
		return res, err
	}
	if ok {
		start = cur.Add(-syncOverlap)
		// Still-pending rows must be re-fetched until they settle, however old.
		pend, any, err := s.store.OldestPending(ctx, id)
		if err != nil {
			return res, err
		}
		if any && pend.Add(-24*time.Hour).Before(start) {
			start = pend.Add(-24 * time.Hour)
		}
		if floor := now.AddDate(0, 0, -maxDays); start.Before(floor) {
			start = floor
		}
	}
	start = start.Truncate(time.Second)
	seen := map[string]bool{}
	for from := start; from.Before(now); from = from.Add(syncWindow) {
		to := from.Add(syncWindow)
		if to.After(now) {
			to = now
		}
		vs, err := s.fetchWindow(ctx, id, from, to)
		if err != nil {
			return res, fmt.Errorf("sync account %s: %w", id, err)
		}
		var rows []store.Tx
		for _, v := range vs {
			if seen[v.ID] || v.Amount == "" { // ponytail: leg-less transactions have no amount; skipped
				continue
			}
			seen[v.ID] = true
			t, err := toStoreTx(v, id)
			if err != nil {
				return res, fmt.Errorf("sync account %s: %w", id, err)
			}
			rows = append(rows, t)
		}
		ins, upd, err := s.store.Upsert(ctx, rows)
		if err != nil {
			return res, err
		}
		res.Fetched += len(rows)
		res.Inserted += ins
		res.Updated += upd
	}
	if err := s.store.SetSyncedThrough(ctx, id, now); err != nil {
		return res, err
	}
	res.SyncedThrough = ts(now)
	return res, nil
}

// Sync copies transactions from Revolut into the local store (read-only toward Revolut).
func (s *Service) Sync(ctx context.Context, o SyncOptions, now time.Time) (SyncResult, error) {
	res := SyncResult{Accounts: []AccountSync{}}
	if s.store == nil {
		return res, errNoStore
	}
	days := o.Days
	if days == 0 {
		days = defaultDays
	}
	if days < 0 || days > maxDays {
		return res, fmt.Errorf("days must be between 1 and %d", maxDays)
	}
	now = now.UTC().Truncate(time.Second)
	if err := s.throttle(); err != nil {
		return res, err
	}
	accts, err := s.accounts(ctx)
	if err != nil {
		return res, err
	}
	var ids []string
	for _, a := range accts {
		if o.Account == "" || o.Account == a.ID {
			ids = append(ids, a.ID)
		}
	}
	if o.Account != "" && len(ids) == 0 {
		return res, fmt.Errorf("unknown account %q: use an id from list_accounts", o.Account)
	}
	for _, id := range ids {
		r, err := s.syncAccount(ctx, id, days, now)
		if err != nil {
			return res, err
		}
		res.Accounts = append(res.Accounts, r)
	}
	return res, nil
}

func (s *Service) query(ctx context.Context, from, to time.Time, account string, states ...string) ([]store.Tx, error) {
	return s.store.Query(ctx, store.Query{From: from, To: to, AccountID: account, States: states})
}

func (s *Service) SpendingSummary(ctx context.Context, f LocalFilter, groupBy string, top int, now time.Time) ([]SpendGroupView, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	from, to, err := ParseRange(f.From, f.To, now)
	if err != nil {
		return nil, err
	}
	if groupBy == "" {
		groupBy = "merchant"
	}
	txs, err := s.query(ctx, from, to, f.Account, "completed")
	if err != nil {
		return nil, err
	}
	gs, err := analysis.SpendingSummary(txs, groupBy, top)
	if err != nil {
		return nil, err
	}
	out := make([]SpendGroupView, 0, len(gs))
	for _, g := range gs {
		out = append(out, SpendGroupView{Key: g.Key, Currency: g.Currency, Total: g.Total.String(), Count: g.Count})
	}
	return out, nil
}

func (s *Service) Recurring(ctx context.Context, account string, lookbackDays, minOccurrences int, now time.Time) ([]RecurringView, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	if lookbackDays == 0 {
		lookbackDays = defaultDays
	}
	if lookbackDays < 0 || lookbackDays > maxDays {
		return nil, fmt.Errorf("lookback_days must be between 1 and %d", maxDays)
	}
	now = now.UTC()
	txs, err := s.query(ctx, now.AddDate(0, 0, -lookbackDays), now, account, "completed")
	if err != nil {
		return nil, err
	}
	rs := analysis.FindRecurring(txs, minOccurrences)
	out := make([]RecurringView, 0, len(rs))
	for _, r := range rs {
		out = append(out, RecurringView{Key: r.Key, Currency: r.Currency, Cadence: r.Cadence, Amount: r.Amount.String(),
			IntervalDays: r.IntervalDays, Count: r.Count, LastSeen: ts(r.LastSeen), NextExpected: ts(r.NextExpected)})
	}
	return out, nil
}

func (s *Service) Anomalies(ctx context.Context, f LocalFilter, now time.Time) ([]AnomalyView, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	from, to, err := ParseRange(f.From, f.To, now)
	if err != nil {
		return nil, err
	}
	base := to.AddDate(0, 0, -365)
	if from.Before(base) {
		base = from
	}
	txs, err := s.query(ctx, base, to, f.Account, "completed")
	if err != nil {
		return nil, err
	}
	as := analysis.DetectAnomalies(txs, from, to)
	out := make([]AnomalyView, 0, len(as))
	for _, a := range as {
		out = append(out, AnomalyView{TransactionID: a.TxID, AccountID: a.AccountID, Rule: a.Rule, Reason: a.Reason,
			Amount: a.Amount.String(), Currency: a.Currency, CreatedAt: ts(a.CreatedAt)})
	}
	return out, nil
}

func (s *Service) Export(ctx context.Context, f LocalFilter, state string, now time.Time) (ExportResult, error) {
	if s.store == nil {
		return ExportResult{}, errNoStore
	}
	from, to, err := ParseRange(f.From, f.To, now)
	if err != nil {
		return ExportResult{}, err
	}
	var states []string
	if state != "" {
		states = []string{state}
	}
	txs, err := s.query(ctx, from, to, f.Account, states...)
	if err != nil {
		return ExportResult{}, err
	}
	path, err := export.WriteFile(s.exportDir, txs, now)
	if err != nil {
		return ExportResult{}, err
	}
	return ExportResult{Path: path, Rows: len(txs)}, nil
}
