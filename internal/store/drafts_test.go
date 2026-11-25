package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"
)

var t0 = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

func dr(hash, amt string) LedgerDraft {
	return LedgerDraft{AccountID: "a1", CounterpartyID: "c1", Currency: "GBP", Reference: "inv",
		Amount: decimal.RequireFromString(amt), RequestHash: hash}
}

func lim(day string, open int) Limits {
	return Limits{MaxPerDay: decimal.RequireFromString(day), MaxOpen: open}
}

func TestMigrationAddsDraftTable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{migration1, `INSERT INTO meta(key,value) VALUES('env','sandbox')`, `PRAGMA user_version = 1`,
		`INSERT INTO transactions VALUES('t1','a','card','completed','2026-01-01T00:00:00.000000000Z','1','GBP','0','m','r','c')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	txs, err := s.Query(context.Background(), Query{})
	if err != nil || len(txs) != 1 {
		t.Fatalf("transactions lost: %v %v", txs, err)
	}
	if _, _, err := s.ReserveDraft(context.Background(), dr("h", "1"), lim("10", 5), t0, time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestReserveDraftWithinCaps(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	got, deduped, err := s.ReserveDraft(ctx, dr("h1", "400"), lim("1000", 5), t0, time.Minute)
	if err != nil || deduped || got.Status != DraftReserved || len(got.ID) != 16 {
		t.Fatalf("%+v %v %v", got, deduped, err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h2", "600"), lim("1000", 5), t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.ReserveDraft(ctx, dr("h3", "0.01"), lim("1000", 5), t0, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "daily") || !strings.Contains(err.Error(), "remaining") {
		t.Fatalf("want daily cap error, got %v", err)
	}
}

func TestReserveDraftConcurrentNeverExceedsCap(t *testing.T) {
	s := open(t)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := s.ReserveDraft(context.Background(), dr(fmt.Sprint("h", i), "100"), lim("1000", 50), t0, time.Minute); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 10 {
		t.Fatalf("reserved %d, want exactly 10", ok.Load())
	}
}

func TestReserveDraftTwoStoresSameFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db.sqlite")
	var stores [2]*Store
	for i := range stores {
		var err error
		if stores[i], err = Open(p, "sandbox"); err != nil {
			t.Fatal(err)
		}
		defer stores[i].Close()
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := stores[i%2].ReserveDraft(context.Background(), dr(fmt.Sprint("h", i), "100"), lim("1000", 50), t0, time.Minute); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 10 {
		t.Fatalf("reserved %d, want exactly 10", ok.Load())
	}
}

func TestReserveDraftRolling24h(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, _, err := s.ReserveDraft(ctx, dr("h1", "1000"), lim("1000", 5), t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h2", "1"), lim("1000", 5), t0.Add(24*time.Hour-time.Minute), time.Minute); err == nil {
		t.Fatal("23h59m old draft must count")
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h3", "1"), lim("1000", 5), t0.Add(24*time.Hour+time.Minute), time.Minute); err != nil {
		t.Fatalf("24h01m old draft must not count: %v", err)
	}
}

func TestReserveDraftOpenLimit(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, _, err := s.ReserveDraft(ctx, dr(fmt.Sprint("h", i), "1"), lim("100", 2), t0, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := s.ReserveDraft(ctx, dr("h9", "1"), lim("100", 2), t0, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "open") {
		t.Fatalf("want open-limit error, got %v", err)
	}
}

func TestReserveDraftDedupesWithinWindow(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	first, _, err := s.ReserveDraft(ctx, dr("same", "5"), lim("100", 5), t0, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	again, deduped, err := s.ReserveDraft(ctx, dr("same", "5"), lim("100", 5), t0.Add(9*time.Minute), 10*time.Minute)
	if err != nil || !deduped || again.ID != first.ID {
		t.Fatalf("%+v %v %v", again, deduped, err)
	}
	next, deduped, err := s.ReserveDraft(ctx, dr("same", "5"), lim("100", 5), t0.Add(11*time.Minute), 10*time.Minute)
	if err != nil || deduped || next.ID == first.ID {
		t.Fatalf("%+v %v %v", next, deduped, err)
	}
}

func TestFailedAndDeletedFreeBudget(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, _, _ := s.ReserveDraft(ctx, dr("h1", "500"), lim("1000", 5), t0, time.Minute)
	b, _, _ := s.ReserveDraft(ctx, dr("h2", "500"), lim("1000", 5), t0, time.Minute)
	if _, _, err := s.ReserveDraft(ctx, dr("h3", "1"), lim("1000", 5), t0, time.Minute); err == nil {
		t.Fatal("cap should be full")
	}
	if err := s.MarkStatus(ctx, a.ID, DraftFailed); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCreated(ctx, b.ID, "rev-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkStatus(ctx, b.ID, DraftDeleted); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h4", "1000"), lim("1000", 5), t0, time.Minute); err != nil {
		t.Fatalf("freed budget should be usable: %v", err)
	}
}

func TestGoneCountsForDayNotOpen(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, _, _ := s.ReserveDraft(ctx, dr("h1", "900"), lim("1000", 1), t0, time.Minute)
	if err := s.MarkCreated(ctx, a.ID, "rev-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkStatus(ctx, a.ID, DraftGone); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h2", "100"), lim("1000", 1), t0, time.Minute); err != nil {
		t.Fatalf("gone must not count as open: %v", err)
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h3", "1"), lim("1000", 5), t0, time.Minute); err == nil {
		t.Fatal("gone must count toward the day")
	}
}

func TestStartupReservedBecomesUnknown(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d, _, err := s.ReserveDraft(ctx, dr("h1", "5"), lim("100", 5), t0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, found, err := s.GetDraft(ctx, d.ID)
	if err != nil || !found || got.Status != DraftUnknown {
		t.Fatalf("%+v %v %v", got, found, err)
	}
	un, err := s.Unresolved(ctx)
	if err != nil || len(un) != 1 {
		t.Fatalf("%v %v", un, err)
	}
	if !got.Amount.Equal(decimal.NewFromInt(5)) || !got.CreatedAt.Equal(t0) {
		t.Fatalf("round trip %+v", got)
	}
}

func TestMarkCreatedRejectsEmptyID(t *testing.T) {
	s := open(t)
	d, _, _ := s.ReserveDraft(context.Background(), dr("h1", "5"), lim("100", 5), t0, time.Minute)
	if err := s.MarkCreated(context.Background(), d.ID, ""); err == nil {
		t.Fatal("empty revolut id accepted")
	}
	if err := s.MarkStatus(context.Background(), d.ID, DraftCreated); err == nil {
		t.Fatal("MarkStatus must not set created without an id")
	}
	if err := s.MarkStatus(context.Background(), "nope", DraftFailed); err == nil {
		t.Fatal("unknown ledger id accepted")
	}
}

func TestListsAndLookups(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, _, _ := s.ReserveDraft(ctx, dr("h1", "1"), lim("100", 5), t0, time.Minute)
	b, _, _ := s.ReserveDraft(ctx, dr("h2", "2"), lim("100", 5), t0.Add(time.Second), time.Minute)
	if err := s.MarkCreated(ctx, a.ID, "rev-a"); err != nil {
		t.Fatal(err)
	}
	if oc, _ := s.OpenCreated(ctx); len(oc) != 1 || oc[0].ID != a.ID {
		t.Fatalf("%v", oc)
	}
	if g, ok, _ := s.GetDraftByRevolutID(ctx, "rev-a"); !ok || g.ID != a.ID {
		t.Fatal("by revolut id")
	}
	if _, ok, _ := s.GetDraftByRevolutID(ctx, "zzz"); ok {
		t.Fatal("phantom")
	}
	if l, _ := s.ListDrafts(ctx); len(l) != 2 || l[0].ID != b.ID {
		t.Fatalf("newest first: %v", l)
	}
}

func TestDraftHashDistinguishesFields(t *testing.T) {
	a := dr("", "1")
	a.Reference = "a|2026-12-01"
	b := dr("", "1")
	b.Reference = "a"
	b.ScheduleFor = "2026-12-01"
	if DraftHash(a) == DraftHash(b) {
		t.Fatal("hash collision across fields")
	}
	if DraftHash(a) != DraftHash(a) {
		t.Fatal("unstable")
	}
}

func TestOpenPathWithSpecialChars(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a b?c#d%e", "db.sqlite")
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

func TestAmbiguousStatusesStillConsumeBudget(t *testing.T) {
	for _, st := range []string{"unknown", "created"} {
		t.Run(st, func(t *testing.T) {
			s := open(t)
			ctx := context.Background()
			a, _, err := s.ReserveDraft(ctx, dr("h1", "900"), lim("1000", 1), t0, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if st == "unknown" {
				err = s.MarkStatus(ctx, a.ID, DraftUnknown)
			} else {
				err = s.MarkCreated(ctx, a.ID, "rev-1")
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.ReserveDraft(ctx, dr("h2", "101"), lim("1000", 5), t0, time.Minute); err == nil {
				t.Fatal("daily cap must count it")
			}
			if _, _, err := s.ReserveDraft(ctx, dr("h3", "1"), lim("1000", 1), t0, time.Minute); err == nil {
				t.Fatal("open limit must count it")
			}
			got, deduped, err := s.ReserveDraft(ctx, dr("h1", "900"), lim("1000", 5), t0, time.Minute)
			if err != nil || !deduped || got.ID != a.ID {
				t.Fatalf("dedupe must hit: %+v %v %v", got, deduped, err)
			}
		})
	}
}

func TestInFlightReservationSurvivesReopen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := s.ReserveDraft(ctx, dr("h1", "900"), lim("1000", 1), t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(p, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.ReserveDraft(ctx, dr("h2", "101"), lim("1000", 5), t0, time.Minute); err == nil {
		t.Fatal("daily cap must still count it")
	}
	if _, _, err := s.ReserveDraft(ctx, dr("h3", "1"), lim("1000", 1), t0, time.Minute); err == nil {
		t.Fatal("open limit must still count it")
	}
	if _, deduped, err := s.ReserveDraft(ctx, dr("h1", "900"), lim("1000", 5), t0, time.Minute); err != nil || !deduped {
		t.Fatalf("dedupe must hit the unknown row: %v %v", deduped, err)
	}
}

func TestStatusTransitionsGuarded(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, _, _ := s.ReserveDraft(ctx, dr("h1", "5"), lim("100", 5), t0, time.Minute)
	if err := s.MarkCreated(ctx, a.ID, "rev-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkStatus(ctx, a.ID, DraftFailed); err == nil {
		t.Fatal("failed must be refused on a created row")
	}
	if err := s.MarkStatus(ctx, a.ID, DraftGone); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkStatus(ctx, a.ID, DraftDeleted); err == nil {
		t.Fatal("deleted must be refused on a gone row")
	}
	if err := s.MarkCreated(ctx, a.ID, "rev-2"); err == nil {
		t.Fatal("created must be refused on a gone row")
	}
	got, _, _ := s.GetDraft(ctx, a.ID)
	if got.Status != DraftGone || got.RevolutID != "rev-1" {
		t.Fatalf("%+v", got)
	}
	b, _, _ := s.ReserveDraft(ctx, dr("h2", "5"), lim("100", 5), t0, time.Minute)
	if err := s.MarkStatus(ctx, b.ID, DraftFailed); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCreated(ctx, b.ID, "rev-3"); err != nil {
		t.Fatalf("title resolution may recover a failed row: %v", err)
	}
}
