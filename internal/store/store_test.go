package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "db.sqlite"), "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func tx(id, acct, state, amt string, at time.Time) Tx {
	return Tx{ID: id, AccountID: acct, Type: "card_payment", State: state, CreatedAt: at,
		Amount: decimal.RequireFromString(amt), Currency: "GBP", Merchant: "Shop"}
}

func TestOpenCreatesFileMode0600AndDir0700(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	p := filepath.Join(dir, "x.db")
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fi, _ := os.Stat(p)
	di, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", fi.Mode().Perm(), di.Mode().Perm())
	}
}

func TestOpenTightensExistingModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	p := filepath.Join(dir, "x.db")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode().Perm())
	}
}

func TestOpenRefusesEnvMismatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = Open(p, "production")
	if err == nil || !strings.Contains(err.Error(), "sandbox") || !strings.Contains(err.Error(), "production") {
		t.Fatalf("err=%v", err)
	}
	s, err = Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

func TestUpsertIsIdempotentAndUpdates(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	txs := []Tx{tx("1", "a", "pending", "-1", now), tx("2", "a", "completed", "-2", now), tx("3", "a", "completed", "-3", now)}
	if i, u, err := s.Upsert(ctx, txs); err != nil || i != 3 || u != 0 {
		t.Fatalf("%d %d %v", i, u, err)
	}
	if i, u, _ := s.Upsert(ctx, txs); i != 0 || u != 0 {
		t.Fatalf("rerun %d %d", i, u)
	}
	txs[0].State = "completed"
	if i, u, _ := s.Upsert(ctx, txs); i != 0 || u != 1 {
		t.Fatalf("update %d %d", i, u)
	}
	got, _ := s.Query(ctx, Query{})
	if len(got) != 3 {
		t.Fatalf("rows %d", len(got))
	}
	for _, g := range got {
		if g.State != "completed" {
			t.Fatalf("%+v", g)
		}
	}
}

func TestAmountRoundTripsExactly(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a, b := tx("1", "a", "completed", "-0.1", now), tx("2", "a", "completed", "1234.567", now)
	b.Fee = decimal.RequireFromString("0.01")
	s.Upsert(ctx, []Tx{a, b})
	got, _ := s.Query(ctx, Query{})
	for _, g := range got {
		want := a
		if g.ID == "2" {
			want = b
		}
		if !g.Amount.Equal(want.Amount) || !g.Fee.Equal(want.Fee) {
			t.Fatalf("%v %v", g.Amount, g.Fee)
		}
	}
}

func TestQueryFilters(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	d := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	s.Upsert(ctx, []Tx{
		tx("1", "a", "completed", "-1", d(1)),
		tx("2", "a", "pending", "-1", d(2)),
		tx("3", "b", "completed", "-1", d(3)),
		tx("4", "a", "completed", "-1", d(3)),
	})
	ids := func(q Query) string {
		r, err := s.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var o []string
		for _, x := range r {
			o = append(o, x.ID)
		}
		return strings.Join(o, ",")
	}
	if g := ids(Query{}); g != "3,4,2,1" {
		t.Fatalf("order %s", g)
	}
	if g := ids(Query{AccountID: "a"}); g != "4,2,1" {
		t.Fatal(g)
	}
	if g := ids(Query{From: d(2), To: d(3)}); g != "2" {
		t.Fatalf("range %s", g)
	}
	if g := ids(Query{States: []string{"completed"}}); g != "3,4,1" {
		t.Fatal(g)
	}
}

func TestSyncedThroughRoundTrip(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, ok, err := s.SyncedThrough(ctx, "a"); ok || err != nil {
		t.Fatal(ok, err)
	}
	want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3600))
	if err := s.SetSyncedThrough(ctx, "a", want); err != nil {
		t.Fatal(err)
	}
	got, ok, _ := s.SyncedThrough(ctx, "a")
	if !ok || !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("%v %v", got, ok)
	}
}
