package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

var syncNow = time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)

func newLocal(t *testing.T, api API) (*Service, *store.Store, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"), "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	exp := filepath.Join(t.TempDir(), "exports")
	return New(api).WithStore(st, exp), st, exp
}

func rowCount(t *testing.T, st *store.Store) int {
	t.Helper()
	rs, err := st.Query(context.Background(), store.Query{})
	if err != nil {
		t.Fatal(err)
	}
	return len(rs)
}

func at(id string, when time.Time, state, merchant, amt string) revolut.Transaction {
	return revolut.Transaction{
		ID: id, State: state, CreatedAt: when, Merchant: &revolut.Merchant{Name: merchant},
		Legs: []revolut.Leg{{Currency: "EUR", Amount: decimal.RequireFromString(amt)}},
	}
}

func TestSyncRerunNoDuplicates(t *testing.T) {
	api := &fakeAPI{txs: []revolut.Transaction{at("t1", syncNow.Add(-24*time.Hour), "completed", "Shop", "-5"), at("t2", syncNow.Add(-48*time.Hour), "completed", "Shop", "-6")}}
	s, st, _ := newLocal(t, api)
	r1, err := s.Sync(context.Background(), SyncOptions{Days: 30}, syncNow)
	if err != nil || r1.Accounts[0].Inserted != 2 {
		t.Fatalf("first: %+v %v", r1, err)
	}
	r2, err := s.Sync(context.Background(), SyncOptions{Days: 30}, syncNow.Add(time.Hour))
	if err != nil || r2.Accounts[0].Inserted != 0 || r2.Accounts[0].Updated != 0 || rowCount(t, st) != 2 {
		t.Fatalf("second: %+v %v rows=%d", r2, err, rowCount(t, st))
	}
}

func TestSyncPicksUpPendingToCompleted(t *testing.T) {
	api := &fakeAPI{txs: []revolut.Transaction{at("t1", syncNow.Add(-24*time.Hour), "pending", "Shop", "-5")}}
	s, st, _ := newLocal(t, api)
	if _, err := s.Sync(context.Background(), SyncOptions{Days: 30}, syncNow); err != nil {
		t.Fatal(err)
	}
	api.txs[0].State = "completed"
	r, err := s.Sync(context.Background(), SyncOptions{}, syncNow.Add(time.Hour))
	if err != nil || r.Accounts[0].Updated != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	rs, _ := st.Query(context.Background(), store.Query{})
	if len(rs) != 1 || rs[0].State != "completed" {
		t.Fatalf("%+v", rs)
	}
}

func TestSyncRefreshesOldPending(t *testing.T) {
	api := &fakeAPI{txs: []revolut.Transaction{at("t1", syncNow.Add(-10*24*time.Hour), "pending", "Shop", "-5")}}
	s, st, _ := newLocal(t, api)
	if _, err := s.Sync(context.Background(), SyncOptions{Days: 30}, syncNow); err != nil {
		t.Fatal(err)
	}
	api.txs[0].State = "completed"
	if _, err := s.Sync(context.Background(), SyncOptions{}, syncNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rs, _ := st.Query(context.Background(), store.Query{})
	if len(rs) != 1 || rs[0].State != "completed" {
		t.Fatalf("%+v", rs)
	}
}

func TestSyncSplitsDenseWindow(t *testing.T) {
	api := &fakeAPI{}
	for i := 0; i < 1500; i++ {
		api.txs = append(api.txs, at(fmt.Sprintf("d%04d", i), syncNow.Add(-time.Duration(i)*6*time.Minute), "completed", "Shop", "-1"))
	}
	s, st, _ := newLocal(t, api)
	r, err := s.Sync(context.Background(), SyncOptions{Days: 7}, syncNow)
	if err != nil {
		t.Fatal(err)
	}
	if rowCount(t, st) != 1500 || r.Accounts[0].Fetched != 1500 {
		t.Fatalf("rows=%d %+v", rowCount(t, st), r)
	}
	if len(api.reqs) < 3 || len(api.reqs) > 20 {
		t.Fatalf("requests = %d", len(api.reqs))
	}
}

type denseAPI struct{ *fakeAPI }

func (d denseAPI) ListTransactions(_ context.Context, q revolut.TxQuery) ([]revolut.Transaction, error) {
	var out []revolut.Transaction
	for i := 0; i < q.Count; i++ {
		out = append(out, at(fmt.Sprintf("x%d", i), q.To, "completed", "Shop", "-1"))
	}
	return out, nil
}

func TestSyncDenseHourErrors(t *testing.T) {
	s, st, _ := newLocal(t, denseAPI{&fakeAPI{}})
	if _, err := s.Sync(context.Background(), SyncOptions{Days: 7}, syncNow); err == nil {
		t.Fatal("want error")
	}
	if _, ok, _ := st.SyncedThrough(context.Background(), "a1"); ok {
		t.Fatal("cursor advanced")
	}
}

type failAPI struct {
	*fakeAPI
	fail bool
}

func (f *failAPI) ListTransactions(ctx context.Context, q revolut.TxQuery) ([]revolut.Transaction, error) {
	if f.fail {
		return nil, errors.New("boom")
	}
	return f.fakeAPI.ListTransactions(ctx, q)
}

func TestSyncFailureKeepsCursor(t *testing.T) {
	api := &failAPI{fakeAPI: &fakeAPI{}}
	s, st, _ := newLocal(t, api)
	if _, err := s.Sync(context.Background(), SyncOptions{Days: 7}, syncNow); err != nil {
		t.Fatal(err)
	}
	api.fail = true
	if _, err := s.Sync(context.Background(), SyncOptions{}, syncNow.Add(24*time.Hour)); err == nil {
		t.Fatal("want error")
	}
	got, _, _ := st.SyncedThrough(context.Background(), "a1")
	if !got.Equal(syncNow) {
		t.Fatalf("cursor moved to %v", got)
	}
}

func TestSyncUnknownAccountRejected(t *testing.T) {
	s, _, _ := newLocal(t, &fakeAPI{})
	if _, err := s.Sync(context.Background(), SyncOptions{Account: "nope"}, syncNow); err == nil {
		t.Fatal("want error")
	}
	if _, err := s.Sync(context.Background(), SyncOptions{Days: 400}, syncNow); err == nil {
		t.Fatal("want days error")
	}
}

func TestLocalMethodsNeedStore(t *testing.T) {
	s := New(&fakeAPI{})
	ctx := context.Background()
	_, e1 := s.Sync(ctx, SyncOptions{}, syncNow)
	_, e2 := s.SpendingSummary(ctx, LocalFilter{}, "merchant", 5, syncNow)
	_, e3 := s.Recurring(ctx, "", 0, 0, syncNow)
	_, e4 := s.Anomalies(ctx, LocalFilter{}, syncNow)
	_, e5 := s.Export(ctx, LocalFilter{}, "", syncNow)
	for _, e := range []error{e1, e2, e3, e4, e5} {
		if e == nil || e.Error() != "local store not configured" {
			t.Fatalf("got %v", e)
		}
	}
}

func seed(t *testing.T, st *store.Store, txs ...store.Tx) {
	t.Helper()
	if _, _, err := st.Upsert(context.Background(), txs); err != nil {
		t.Fatal(err)
	}
}

func stx(id, merchant, amt string, when time.Time) store.Tx {
	return store.Tx{ID: id, AccountID: "a1", Type: "card_payment", State: "completed", CreatedAt: when,
		Amount: decimal.RequireFromString(amt), Currency: "EUR", Fee: decimal.Zero, Merchant: merchant}
}

func TestSpendingSummaryFromStore(t *testing.T) {
	s, st, _ := newLocal(t, &fakeAPI{})
	empty, err := s.SpendingSummary(context.Background(), LocalFilter{}, "merchant", 5, syncNow)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("%v %v", empty, err)
	}
	seed(t, st, stx("1", "Shop", "-5.50", syncNow.Add(-time.Hour)), stx("2", "Shop", "-4.50", syncNow.Add(-2*time.Hour)), stx("3", "Pay", "100", syncNow.Add(-time.Hour)))
	gs, err := s.SpendingSummary(context.Background(), LocalFilter{}, "merchant", 5, syncNow)
	if err != nil || len(gs) != 1 || gs[0].Total != "10" || gs[0].Count != 2 || gs[0].Currency != "EUR" {
		t.Fatalf("%+v %v", gs, err)
	}
}

func TestRecurringFromStore(t *testing.T) {
	s, st, _ := newLocal(t, &fakeAPI{})
	for i := 0; i < 4; i++ {
		seed(t, st, stx(fmt.Sprintf("r%d", i), "Netflix", "-9.99", syncNow.AddDate(0, 0, -30*i-3)))
	}
	rs, err := s.Recurring(context.Background(), "", 0, 3, syncNow)
	if err != nil || len(rs) != 1 || rs[0].Cadence != "monthly" || rs[0].Amount != "9.99" || rs[0].Count != 4 {
		t.Fatalf("%+v %v", rs, err)
	}
}

func TestAnomaliesFromStore(t *testing.T) {
	s, st, _ := newLocal(t, &fakeAPI{})
	for i := 0; i < 10; i++ {
		seed(t, st, stx(fmt.Sprintf("h%d", i), "Shop", "-10", syncNow.AddDate(0, 0, -60-2*i)))
	}
	seed(t, st, stx("big", "Shop", "-500", syncNow.Add(-24*time.Hour)))
	as, err := s.Anomalies(context.Background(), LocalFilter{}, syncNow)
	found := false
	for _, a := range as {
		found = found || a.TransactionID == "big"
	}
	if err != nil || !found {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestExportWritesFileAndCounts(t *testing.T) {
	s, st, exp := newLocal(t, &fakeAPI{})
	seed(t, st, stx("1", "=HYPERLINK(\"x\")", "-5", syncNow.Add(-time.Hour)), stx("2", "Shop", "-6", syncNow.Add(-2*time.Hour)))
	r, err := s.Export(context.Background(), LocalFilter{}, "completed", syncNow)
	if err != nil || r.Rows != 2 || filepath.Dir(r.Path) != exp {
		t.Fatalf("%+v %v", r, err)
	}
	if fi, _ := os.Stat(r.Path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode())
	}
	if di, _ := os.Stat(exp); di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
	b, err := os.ReadFile(r.Path)
	if err != nil || !strings.Contains(string(b), "'=HYPERLINK") {
		t.Fatalf("%s %v", b, err)
	}
}

// Revolut rate-limits bursts: one request per week of history got HTTP 429 on
// the sandbox. A quiet account's full backfill must stay a handful of calls.
func TestSyncBackfillStaysWithinAFewRequests(t *testing.T) {
	api := &fakeAPI{txs: []revolut.Transaction{at("t1", syncNow.Add(-200*24*time.Hour), "completed", "Shop", "-5")}}
	s, st, _ := newLocal(t, api)
	if _, err := s.Sync(context.Background(), SyncOptions{Days: maxDays}, syncNow); err != nil {
		t.Fatal(err)
	}
	if len(api.reqs) > 5 || rowCount(t, st) != 1 {
		t.Fatalf("requests=%d rows=%d", len(api.reqs), rowCount(t, st))
	}
}
