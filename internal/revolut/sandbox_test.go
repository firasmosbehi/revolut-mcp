package revolut_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
)

const sandboxBaseURL = "https://sandbox-b2b.revolut.com/api/1.0"

// TestSandboxSmoke hits the Revolut sandbox. It is skipped unless
// REVOLUT_SANDBOX_TEST=1 and refuses to run unless the config resolves to sandbox.
func TestSandboxSmoke(t *testing.T) {
	if os.Getenv("REVOLUT_SANDBOX_TEST") != "1" {
		t.Skip("set REVOLUT_SANDBOX_TEST=1 (and a sandbox REVOLUT_API_KEY) to run")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Env != "sandbox" {
		t.Fatalf("refusing to run: env is %q, want \"sandbox\"", cfg.Env)
	}
	if cfg.BaseURL != sandboxBaseURL {
		t.Fatalf("refusing to run: base URL is not the sandbox URL")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := revolut.New(cfg.BaseURL, cfg.APIKey, nil).WithSigner(sandboxSigner(t, cfg.SigningKeyPath))

	accts, err := c.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	t.Logf("accounts: %d", len(accts))

	txs, err := c.ListTransactions(ctx, revolut.TxQuery{Count: 10})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	t.Logf("transactions: %d", len(txs))
}

// sandboxSigner returns nil (unsigned) when no key path is configured.
func sandboxSigner(t *testing.T, path string) *revolut.Signer {
	t.Helper()
	if path == "" {
		return nil
	}
	s, err := revolut.LoadSigner(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
