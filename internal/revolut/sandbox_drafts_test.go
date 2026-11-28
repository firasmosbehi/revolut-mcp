package revolut_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
)

// TestSandboxDraftRoundTrip creates, reads and deletes one draft in the
// Revolut sandbox. Skipped unless REVOLUT_SANDBOX_WRITE_TEST=1; refuses to run
// outside the sandbox. It logs ids only.
func TestSandboxDraftRoundTrip(t *testing.T) {
	if os.Getenv("REVOLUT_SANDBOX_WRITE_TEST") != "1" {
		t.Skip("set REVOLUT_SANDBOX_WRITE_TEST=1 plus the draft gates to run")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Env != "sandbox" || cfg.BaseURL != sandboxBaseURL {
		t.Fatalf("refusing to run: not the sandbox")
	}
	if !cfg.EnableDrafts {
		t.Fatal("refusing to run: payment drafts are not enabled in config")
	}
	acct, cp := os.Getenv("REVOLUT_SANDBOX_ACCOUNT_ID"), os.Getenv("REVOLUT_SANDBOX_COUNTERPARTY_ID")
	if acct == "" || cp == "" {
		t.Skip("set REVOLUT_SANDBOX_ACCOUNT_ID and REVOLUT_SANDBOX_COUNTERPARTY_ID")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// The draft currency must match the source account; take it from the account.
	accts, err := revolut.New(cfg.BaseURL, cfg.APIKey, nil).WithSigner(sandboxSigner(t, cfg.SigningKeyPath)).ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	currency := ""
	for _, a := range accts {
		if a.ID == acct {
			currency = a.Currency
		}
	}
	if currency == "" {
		t.Fatal("sandbox account not found")
	}

	w := revolut.NewDraftWriter(cfg.BaseURL, cfg.WriteKey, nil)
	w.WithSigner(sandboxSigner(t, cfg.WriteSigningKeyPath))
	mk := func(title, schedule string) revolut.PaymentDraftRequest {
		return revolut.PaymentDraftRequest{Title: title, ScheduleFor: schedule, Payment: revolut.DraftPayment{
			AccountID: acct, CounterpartyID: cp, Amount: decimal.NewFromInt(1),
			Currency: currency, Reference: "sandbox test",
		}}
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	title := "revolut-mcp " + hex.EncodeToString(b)

	id, err := w.CreatePaymentDraft(ctx, mk(title, ""))
	if err != nil {
		t.Fatalf("CreatePaymentDraft: %v", err)
	}
	t.Logf("created draft id=%s", id)
	deleted := false
	defer func() {
		if !deleted {
			_ = w.DeletePaymentDraft(context.Background(), id)
		}
	}()

	list, err := w.ListPaymentDrafts(ctx)
	if err != nil {
		t.Fatalf("ListPaymentDrafts: %v", err)
	}
	found := false
	for _, d := range list {
		if d.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("created id %s not in list", id)
	}

	info, ok, err := w.GetPaymentDraft(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetPaymentDraft ok=%v err=%v", ok, err)
	}
	if info.Title != title {
		t.Fatalf("title did not round-trip")
	}

	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	if sid, err := w.CreatePaymentDraft(ctx, mk(title+"s", tomorrow)); err != nil {
		t.Logf("schedule_for %s rejected: %v", tomorrow, err)
	} else {
		t.Logf("schedule_for %s accepted, id=%s", tomorrow, sid)
		if err := w.DeletePaymentDraft(ctx, sid); err != nil {
			t.Errorf("delete scheduled draft %s: %v", sid, err)
		}
	}

	if err := w.DeletePaymentDraft(ctx, id); err != nil {
		t.Fatalf("DeletePaymentDraft: %v", err)
	}
	deleted = true
	if _, ok, err := w.GetPaymentDraft(ctx, id); err != nil || ok {
		t.Fatalf("after delete: ok=%v err=%v", ok, err)
	}
}
