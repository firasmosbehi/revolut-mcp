package service

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/policy"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

func TestSlowListedDraftIsRelinkedFromGone(t *testing.T) {
	s, f, st := draftSvc(t)
	ctx := context.Background()
	f.createErr = context.DeadlineExceeded
	if _, err := s.DraftPayment(ctx, in("10"), now0); err == nil {
		t.Fatal("want unknown outcome")
	}
	f.createErr = nil
	s.now = func() time.Time { return now0.Add(5 * time.Minute) }
	if _, err := s.ListPaymentDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ListDrafts(ctx)
	if rows[0].Status != store.DraftGone {
		t.Fatal(rows[0].Status)
	}
	f.listed = []revolut.PaymentDraftInfo{{ID: "late-1", Title: titlePrefix + rows[0].ID}}
	v, err := s.ListPaymentDrafts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ = st.ListDrafts(ctx); rows[0].Status != store.DraftCreated || rows[0].RevolutID != "late-1" || !v[0].CreatedByThisServer {
		t.Fatalf("%+v %+v", rows[0], v)
	}
}

func TestLostLedgerOrphansBlockNewDrafts(t *testing.T) {
	s, f, _ := draftSvc(t)
	for _, h := range []string{"0000000000000001", "0000000000000002", "0000000000000003", "0000000000000004", "0000000000000005"} {
		f.listed = append(f.listed, revolut.PaymentDraftInfo{ID: "r-" + h, Title: titlePrefix + h})
	}
	if _, err := s.DraftPayment(context.Background(), in("1"), now0); err == nil || len(f.creates) != 0 {
		t.Fatal("empty ledger must not reset the open limit:", err)
	}
	// Titles that are not exactly ours do not count.
	f.listed = []revolut.PaymentDraftInfo{{ID: "h1", Title: "revolut-mcp notes"}, {ID: "h2", Title: "Payroll"},
		{ID: "h3", Title: "revolut-mcp 0000000000000001 copy"}, {ID: "h4", Title: "x"}, {ID: "h5", Title: ""}}
	if _, err := s.DraftPayment(context.Background(), in("1"), now0); err != nil {
		t.Fatal(err)
	}
}

func TestPerCounterpartyCapFromPolicy(t *testing.T) {
	s, f, _ := draftSvc(t)
	s.policy.AllowedCounterparties["cp1"] = policy.Counterparty{Label: "Acme",
		MaxPerDay: map[string]decimal.Decimal{"EUR": decimal.NewFromInt(100)}}
	if _, err := s.DraftPayment(context.Background(), in("100.01"), now0); err == nil || len(f.creates) != 0 {
		t.Fatal("per-counterparty cap ignored:", err)
	}
	if _, err := s.DraftPayment(context.Background(), in("100"), now0); err != nil {
		t.Fatal(err)
	}
}
