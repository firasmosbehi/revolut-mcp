package store

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func memStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir()+"/h.db", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestReserveDraftRejectsIncompleteInput(t *testing.T) {
	s := memStore(t)
	for name, mut := range map[string]func(*LedgerDraft){
		"zero":         func(d *LedgerDraft) { d.Amount = decimal.Zero },
		"negative":     func(d *LedgerDraft) { d.Amount = decimal.NewFromInt(-5) },
		"account":      func(d *LedgerDraft) { d.AccountID = "" },
		"counterparty": func(d *LedgerDraft) { d.CounterpartyID = "" },
		"currency":     func(d *LedgerDraft) { d.Currency = "" },
	} {
		d := dr(name, "1")
		mut(&d)
		if _, _, err := s.ReserveDraft(context.Background(), d, lim("10", 5), t0, time.Minute); err == nil {
			t.Error(name, "accepted")
		}
	}
}

func TestCounterpartyDayCap(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	l := lim("1000", 50)
	capC := decimal.NewFromInt(100)
	l.CounterpartyMaxPerDay = &capC
	if _, _, err := s.ReserveDraft(ctx, dr("a", "60"), l, t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("b", "40.01"), l, t0, time.Minute); err == nil {
		t.Fatal("counterparty cap exceeded")
	}
	other := dr("c", "100")
	other.CounterpartyID = "c2"
	if _, _, err := s.ReserveDraft(ctx, other, l, t0, time.Minute); err != nil {
		t.Fatal("another counterparty's spend must not count:", err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("d", "40"), l, t0, time.Minute); err != nil {
		t.Fatal("exactly at the cap must pass:", err)
	}
}

func TestOrphansCountAgainstOpenLimit(t *testing.T) {
	s := memStore(t)
	l := lim("1000", 2)
	l.Orphans = 2
	if _, _, err := s.ReserveDraft(context.Background(), dr("a", "1"), l, t0, time.Minute); err == nil {
		t.Fatal("orphans ignored")
	}
}

func TestGoneAndFailedCanBeRelinked(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	d, _, err := s.ReserveDraft(ctx, dr("a", "1"), lim("10", 5), t0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.MarkStatus(ctx, d.ID, DraftUnknown))
	must(s.MarkStatus(ctx, d.ID, DraftGone))
	if rs, _ := s.Relinkable(ctx); len(rs) != 1 {
		t.Fatal("gone row not relinkable", rs)
	}
	must(s.MarkCreated(ctx, d.ID, "rev-1"))
	must(s.MarkCreated(ctx, d.ID, "rev-1")) // same link again is a no-op
	if s.MarkCreated(ctx, d.ID, "rev-2") == nil {
		t.Fatal("must not re-point a created row")
	}
	must(s.MarkStatus(ctx, d.ID, DraftDeleted))
	if s.MarkCreated(ctx, d.ID, "rev-1") == nil {
		t.Fatal("deleted must stay deleted")
	}
	if rs, _ := s.Relinkable(ctx); len(rs) != 0 {
		t.Fatal(rs)
	}
}

// A resolver holding a stale view must not turn a row someone else just linked
// into gone.
func TestExpireUnresolvedLeavesLinkedRow(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	d, _, err := s.ReserveDraft(ctx, dr("a", "1"), lim("10", 5), t0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCreated(ctx, d.ID, "rev-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ExpireUnresolved(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.GetDraft(ctx, d.ID); got.Status != DraftCreated {
		t.Fatal(got.Status)
	}
}

func TestFailedRowIsRelinkable(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	d, _, _ := s.ReserveDraft(ctx, dr("a", "1"), lim("10", 5), t0, time.Minute)
	if err := s.MarkStatus(ctx, d.ID, DraftFailed); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.Relinkable(ctx); len(rs) != 1 {
		t.Fatal(rs)
	}
}

func TestCounterpartyCapCountsGone(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	l := lim("1000", 50)
	c := decimal.NewFromInt(100)
	l.CounterpartyMaxPerDay = &c
	d, _, err := s.ReserveDraft(ctx, dr("a", "100"), l, t0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ExpireUnresolved(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("b", "1"), l, t0, time.Minute); err == nil {
		t.Fatal("gone spend must still count")
	}
}
