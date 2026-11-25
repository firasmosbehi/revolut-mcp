package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
)

type fakeAPI struct {
	txs   []revolut.Transaction // any order
	fixed bool                  // ignore From/To and always return txs (newest first)
	cps   []revolut.Counterparty
	reqs  []revolut.TxQuery
	calls int
}

func (f *fakeAPI) ListAccounts(context.Context) ([]revolut.Account, error) {
	return []revolut.Account{{ID: "a1", Name: "Main", Currency: "EUR", State: "active", Balance: decimal.RequireFromString("12.50")}}, nil
}

// ListTransactions mimics the API: newest first, "to" inclusive.
func (f *fakeAPI) ListTransactions(_ context.Context, q revolut.TxQuery) ([]revolut.Transaction, error) {
	f.reqs = append(f.reqs, q)
	var out []revolut.Transaction
	// Like the real client, bounds are sent as RFC 3339 with whole seconds.
	from, to := q.From.Truncate(time.Second), q.To.Truncate(time.Second)
	for _, t := range f.txs {
		if !f.fixed {
			if !from.IsZero() && t.CreatedAt.Before(from) {
				continue
			}
			if !to.IsZero() && t.CreatedAt.After(to) {
				continue
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if q.Count > 0 && len(out) > q.Count {
		out = out[:q.Count]
	}
	return out, nil
}

func (f *fakeAPI) GetTransaction(context.Context, string) (revolut.Transaction, error) {
	f.calls++
	return revolut.Transaction{ID: "t"}, nil
}
func (f *fakeAPI) ListCounterparties(context.Context) ([]revolut.Counterparty, error) {
	return f.cps, nil
}
func (f *fakeAPI) GetRate(_ context.Context, from, to string, a *decimal.Decimal) (revolut.Rate, error) {
	f.calls++
	return revolut.Rate{Rate: decimal.RequireFromString("1.1")}, nil
}

func mkTx(i int, base time.Time, merchant string, amt string) revolut.Transaction {
	t := revolut.Transaction{
		ID:        fmt.Sprintf("tx%05d", i),
		State:     "completed",
		CreatedAt: base.Add(-time.Duration(i) * time.Minute),
		Legs:      []revolut.Leg{{Currency: "EUR", Amount: decimal.RequireFromString(amt), Description: "To Bob"}},
	}
	if merchant != "" {
		t.Merchant = &revolut.Merchant{Name: merchant}
	}
	return t
}

func TestParseRange(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f, to, err := ParseRange("2026-01-01", "2026-02-01", now)
	if err != nil || !f.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %v %v %v", f, to, err)
	}
	f, _, err = ParseRange("2026-01-01T10:00:00+02:00", "2026-01-02", now)
	if err != nil || !f.Equal(time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)) || f.Location() != time.UTC {
		t.Fatalf("got %v %v", f, err)
	}
	f, to, err = ParseRange("2026-01-31", "2026-01-31", now)
	if err != nil || !f.Equal(time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("same day: %v %v %v", f, to, err)
	}
	if _, _, err = ParseRange("2026-02-01", "2026-01-01", now); err == nil || !strings.Contains(err.Error(), "from must be before to") {
		t.Fatalf("reversed: %v", err)
	}
	if _, _, err = ParseRange("garbage", "", now); err == nil || !strings.Contains(err.Error(), "invalid date") {
		t.Fatalf("garbage: %v", err)
	}
	if _, _, err = ParseRange("2024-01-01", "2026-01-01", now); err == nil {
		t.Fatal("expected span error")
	}
	f, to, err = ParseRange("", "", now)
	if err != nil || !to.Equal(now) || !f.Equal(now.AddDate(0, 0, -30)) {
		t.Fatalf("default: %v %v %v", f, to, err)
	}
}

func TestListTransactionsPaginates(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	api := &fakeAPI{}
	for i := 0; i < 2500; i++ {
		amt := "-1"
		if i%2 == 0 {
			amt = "-10"
		}
		api.txs = append(api.txs, mkTx(i, base, "", amt))
	}
	svc := New(api)
	got, err := svc.Transactions(context.Background(), TxFilter{Limit: 1000})
	if err != nil || len(got) != 1000 {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
	checkUniqueNewestFirst(t, got)

	// Filter matches every other tx, so two 1000-wide pages are needed.
	api.reqs = nil
	min := decimal.NewFromInt(5)
	got, err = svc.Transactions(context.Background(), TxFilter{Limit: 1000, MinAmount: &min})
	if err != nil || len(got) != 1000 {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
	checkUniqueNewestFirst(t, got)
	if len(api.reqs) != 2 {
		t.Fatalf("requests=%d", len(api.reqs))
	}
	if want := base.Add(-999 * time.Minute).Add(time.Second); !api.reqs[1].To.Equal(want) {
		t.Fatalf("2nd To=%v want %v", api.reqs[1].To, want)
	}
}

func checkUniqueNewestFirst(t *testing.T, got []TxView) {
	t.Helper()
	seen := map[string]bool{}
	for i, g := range got {
		if seen[g.ID] {
			t.Fatalf("duplicate %s", g.ID)
		}
		seen[g.ID] = true
		if i > 0 && g.CreatedAt > got[i-1].CreatedAt {
			t.Fatalf("not newest first at %d", i)
		}
	}
}

func TestPaginationStopsOnSameTimestamps(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour)
	api := &fakeAPI{}
	for i := 0; i < 5; i++ {
		x := mkTx(i, base, "", "-1")
		x.CreatedAt = base
		api.txs = append(api.txs, x)
	}
	got, err := New(api).Transactions(context.Background(), TxFilter{Limit: 10, State: "completed"})
	if err != nil || len(got) != 5 || len(api.reqs) != 1 {
		t.Fatalf("len=%d reqs=%d err=%v", len(got), len(api.reqs), err)
	}
}

func TestFilterMerchantAndAmount(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour)
	api := &fakeAPI{txs: []revolut.Transaction{
		mkTx(1, base, "Starbucks", "-4.50"),
		mkTx(2, base, "STARBUCKS Airport", "-25"),
		mkTx(3, base, "Lidl", "-30"),
		{ID: "nolegs", CreatedAt: base.Add(-time.Hour), Merchant: &revolut.Merchant{Name: "Starbucks"}},
	}}
	svc := New(api)
	min, max := decimal.NewFromInt(10), decimal.NewFromInt(50)
	got, err := svc.Transactions(context.Background(), TxFilter{Merchant: "starbucks", MinAmount: &min, MaxAmount: &max})
	if err != nil || len(got) != 1 || got[0].ID != "tx00002" {
		t.Fatalf("%+v %v", got, err)
	}
	got, _ = svc.Transactions(context.Background(), TxFilter{Counterparty: "to bob"})
	if len(got) != 3 {
		t.Fatalf("counterparty matches=%d", len(got))
	}
}

func TestViewsMaskAndClean(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour)
	tx := mkTx(1, base, "Evil\x1b[2J Shop", "-4.50")
	tx.Card = &revolut.Card{CardNumber: "4111111111111111"}
	fee := decimal.RequireFromString("0.10")
	tx.Legs[0].Fee = &fee
	api := &fakeAPI{txs: []revolut.Transaction{tx}, cps: []revolut.Counterparty{{
		ID: "c1", Name: "Bob\x1b[2J", State: "ok\x1b[2J", Accounts: []revolut.CounterpartyAccount{{
			Currency: "EUR", IBAN: "DE89370400440532013000", AccountNo: "12345678901", BIC: "COBADEFF"}},
	}}}
	svc := New(api)
	got, err := svc.Transactions(context.Background(), TxFilter{})
	if err != nil || len(got) != 1 {
		t.Fatal(err, got)
	}
	g := got[0]
	if g.Card != "**** 1111" || g.Merchant != "Evil Shop" || g.Fee != "0.1" || g.Amount != "-4.5" || g.Currency != "EUR" {
		t.Fatalf("%+v", g)
	}
	cps, _ := svc.Counterparties(context.Background())
	a := cps[0].Accounts[0]
	if cps[0].Name != "Bob" || cps[0].State != "ok" || strings.Contains(a.IBAN, "0440") || strings.Contains(a.AccountNo, "5678") || !strings.HasPrefix(a.IBAN, "DE89") {
		t.Fatalf("%+v", cps[0])
	}
}

func TestRateValidates(t *testing.T) {
	api := &fakeAPI{}
	svc := New(api)
	ctx := context.Background()
	for _, c := range [][3]string{{"usd", "EUR", ""}, {"USD", "EUR", "-5"}, {"USD", "EUR", "0"}, {"USD", "EUR", "abc"}, {"USD", "EURO", ""}} {
		if _, err := svc.Rate(ctx, c[0], c[1], c[2]); err == nil {
			t.Fatalf("expected error for %v", c)
		}
	}
	if api.calls != 0 {
		t.Fatal("API called on invalid input")
	}
	if _, err := svc.Rate(ctx, "USD", "EUR", "10.5"); err != nil {
		t.Fatal(err)
	}
}

func TestTransactionRejectsBadID(t *testing.T) {
	api := &fakeAPI{}
	svc := New(api)
	for _, id := range []string{"", strings.Repeat("a", 65)} {
		if _, err := svc.Transaction(context.Background(), id); err == nil {
			t.Fatalf("expected error for len %d", len(id))
		}
	}
	if api.calls != 0 {
		t.Fatal("API called")
	}
}

func TestPaginationMillisecondBoundary(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(456 * time.Millisecond)
	api := &fakeAPI{}
	for i := 0; i < 2500; i++ {
		x := mkTx(i, base, "", "-1")
		x.CreatedAt = base.Add(-time.Duration(i) * 7 * time.Millisecond)
		if i%2 == 0 {
			x.Legs[0].Amount = decimal.NewFromInt(-10)
		}
		api.txs = append(api.txs, x)
	}
	min := decimal.NewFromInt(5)
	got, err := New(api).Transactions(context.Background(), TxFilter{Limit: 1000, MinAmount: &min})
	if err != nil || len(got) != 1000 || len(api.reqs) < 2 {
		t.Fatalf("len=%d reqs=%d err=%v", len(got), len(api.reqs), err)
	}
	for i, g := range got {
		if want := fmt.Sprintf("tx%05d", i*2); g.ID != want {
			t.Fatalf("gap/dup at %d: got %s want %s", i, g.ID, want)
		}
	}
}

func TestPaginationTerminatesOnRepeatedPage(t *testing.T) {
	base := time.Now().UTC().Add(-time.Hour)
	api := &fakeAPI{fixed: true}
	for i := 0; i < 1000; i++ {
		api.txs = append(api.txs, mkTx(i, base, "", "-1"))
	}
	min := decimal.NewFromInt(100) // matches nothing, so paging would continue
	got, err := New(api).Transactions(context.Background(), TxFilter{Limit: 10, MinAmount: &min})
	if err != nil || len(got) != 0 || len(api.reqs) != 2 {
		t.Fatalf("len=%d reqs=%d err=%v", len(got), len(api.reqs), err)
	}
}

func TestQueriedAccountLeg(t *testing.T) {
	tx := revolut.Transaction{ID: "t1", CreatedAt: time.Now().UTC().Add(-time.Hour), Legs: []revolut.Leg{
		{AccountID: "acc1", Currency: "GBP", Amount: decimal.NewFromInt(-100)},
		{AccountID: "acc2", Currency: "EUR", Amount: decimal.NewFromInt(115)},
	}}
	svc := New(&fakeAPI{txs: []revolut.Transaction{tx}})
	ctx := context.Background()
	got, err := svc.Transactions(ctx, TxFilter{Account: "acc2"})
	if err != nil || len(got) != 1 || got[0].Amount != "115" || got[0].Currency != "EUR" {
		t.Fatalf("%+v %v", got, err)
	}
	min := decimal.NewFromInt(110)
	if got, _ = svc.Transactions(ctx, TxFilter{Account: "acc2", MinAmount: &min}); len(got) != 1 {
		t.Errorf("acc2 should match: %+v", got)
	}
	if got, _ = svc.Transactions(ctx, TxFilter{Account: "acc1", MinAmount: &min}); len(got) != 0 {
		t.Errorf("acc1 should not match: %+v", got)
	}
}

func TestTransactionsBadDatesNoHTTP(t *testing.T) {
	for _, f := range []TxFilter{{From: "garbage"}, {From: "2026-02-01", To: "2026-01-01"}} {
		api := &fakeAPI{}
		if _, err := New(api).Transactions(context.Background(), f); err == nil || len(api.reqs) != 0 {
			t.Errorf("%+v: err=%v reqs=%d", f, err, len(api.reqs))
		}
	}
}
