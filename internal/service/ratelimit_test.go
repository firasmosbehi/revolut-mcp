package service

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRateLimitBlocksAndRefills(t *testing.T) {
	s, f, _ := draftSvc(t)
	now := now0
	s.now = func() time.Time { return now }
	ctx := context.Background()
	for i := range rateBurst {
		if _, err := s.Accounts(ctx); err != nil {
			t.Fatal(i, err)
		}
	}
	for name, call := range map[string]func() error{
		"accounts":       func() error { _, e := s.Accounts(ctx); return e },
		"counterparties": func() error { _, e := s.Counterparties(ctx); return e },
		"transaction":    func() error { _, e := s.Transaction(ctx, "t"); return e },
		"transactions":   func() error { _, e := s.Transactions(ctx, TxFilter{}); return e },
		"rate":           func() error { _, e := s.Rate(ctx, "EUR", "GBP", ""); return e },
		"sync":           func() error { _, e := s.Sync(ctx, SyncOptions{}, now); return e },
		"draft":          func() error { _, e := s.DraftPayment(ctx, in("1"), now); return e },
		"list drafts":    func() error { _, e := s.ListPaymentDrafts(ctx); return e },
		"delete draft":   func() error { return s.DeletePaymentDraft(ctx, "rev-1") },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "rate limit") {
			t.Error(name, "not limited:", err)
		}
	}
	if f.lists != 0 || len(f.creates) != 0 {
		t.Fatal("limited calls reached Revolut")
	}
	now = now.Add(rateEvery)
	if _, err := s.Accounts(ctx); err != nil {
		t.Fatal("no refill:", err)
	}
	if _, err := s.Accounts(ctx); err == nil {
		t.Fatal("refilled more than one token")
	}
}
