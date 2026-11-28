package service

import (
	"context"
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

// A create that timed out may exist even after the row is marked gone, so an
// identical retry inside the dedupe window must not POST again.
func TestRetryAfterGoneDoesNotCreateTwice(t *testing.T) {
	s, f, _ := draftSvc(t)
	ctx := context.Background()
	f.createErr = context.DeadlineExceeded
	if _, err := s.DraftPayment(ctx, in("10"), now0); err == nil {
		t.Fatal("want unknown outcome")
	}
	f.createErr = nil
	later := now0.Add(3 * time.Minute)
	s.now = func() time.Time { return later }
	r, err := s.DraftPayment(ctx, in("10"), later)
	if err != nil || !r.Deduplicated || r.Status != "unknown" || len(f.creates) != 1 {
		t.Fatalf("creates=%d r=%+v err=%v", len(f.creates), r, err)
	}
}

func TestSecondDraftWithKnownTitleUsesAnOpenSlot(t *testing.T) {
	s, f, st := draftSvc(t)
	ctx := context.Background()
	s.policy.MaxOpenDrafts = 2
	r, err := s.DraftPayment(ctx, in("10"), now0)
	if err != nil {
		t.Fatal(err)
	}
	title := titlePrefix + r.LedgerID
	for name, listed := range map[string][]revolut.PaymentDraftInfo{
		"duplicate title": {{ID: "rev-1", Title: title}, {ID: "rev-9", Title: title}},
		"other id":        {{ID: "rev-9", Title: title}},
	} {
		f.listed, f.getFound["rev-1"] = listed, true
		if _, err := s.DraftPayment(ctx, in("11"), now0); err == nil || len(f.creates) != 1 {
			t.Fatal(name, "extra draft not counted:", err)
		}
	}
	// A gone row whose title reappears under another id must not wedge resolution.
	if err := st.MarkStatus(ctx, r.LedgerID, store.DraftGone); err != nil {
		t.Fatal(err)
	}
	f.listed = []revolut.PaymentDraftInfo{{ID: "rev-9", Title: title}}
	if _, err := s.ListPaymentDrafts(ctx); err != nil {
		t.Fatal(err)
	}
}
