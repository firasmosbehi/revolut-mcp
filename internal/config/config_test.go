package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaultsToSandbox(t *testing.T) {
	c, err := Load(env(map[string]string{"REVOLUT_API_KEY": "k"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Env != "sandbox" || c.BaseURL != "https://sandbox-b2b.revolut.com/api/1.0" {
		t.Fatalf("got %q %q", c.Env, c.BaseURL)
	}
	if c.APIKey.Reveal() != "k" {
		t.Fatal("key not loaded")
	}
}

func TestLoadProduction(t *testing.T) {
	c, err := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_ENV": "production"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Env != "production" || c.BaseURL != "https://b2b.revolut.com/api/1.0" {
		t.Fatalf("got %q %q", c.Env, c.BaseURL)
	}
}

func TestLoadRejectsUnknownEnv(t *testing.T) {
	if _, err := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_ENV": "prod"})); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadRequiresKey(t *testing.T) {
	if _, err := Load(env(nil)); err == nil {
		t.Fatal("expected error")
	}
}

func TestAuditPath(t *testing.T) {
	c, _ := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_MCP_AUDIT": "/tmp/a.jsonl"}))
	if c.AuditPath != "/tmp/a.jsonl" {
		t.Fatalf("got %q", c.AuditPath)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	c, _ = Load(env(map[string]string{"REVOLUT_API_KEY": "k"}))
	if want := filepath.Join(dir, "revolut-mcp", "audit.jsonl"); c.AuditPath != want {
		t.Fatalf("got %q want %q", c.AuditPath, want)
	}
}

func TestSecretRedacts(t *testing.T) {
	const raw = "supersecretkey"
	c, err := Load(env(map[string]string{"REVOLUT_API_KEY": raw}))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "key", c.APIKey, "cfg", c)
	out := buf.String() + fmt.Sprintf("%v %s %+v %#v %#v", c.APIKey, c.APIKey, c, c.APIKey, c)
	if strings.Contains(out, raw) {
		t.Fatalf("secret leaked: %s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("no redaction marker: %s", out)
	}
}

func TestLoadDBPathDefaultsPerEnv(t *testing.T) {
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	for _, e := range []string{"sandbox", "production"} {
		c, err := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_ENV": e}))
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, "revolut-mcp", "revolut-"+e+".db"); c.DBPath != want {
			t.Fatalf("got %q want %q", c.DBPath, want)
		}
	}
}

func TestLoadDBPathOverride(t *testing.T) {
	c, _ := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_MCP_DB": "/tmp/x.db"}))
	if c.DBPath != "/tmp/x.db" {
		t.Fatalf("got %q", c.DBPath)
	}
}

func TestLoadExportDirDefaultAndOverride(t *testing.T) {
	c, _ := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_MCP_EXPORT_DIR": "/tmp/ex"}))
	if c.ExportDir != "/tmp/ex" {
		t.Fatalf("got %q", c.ExportDir)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	c, _ = Load(env(map[string]string{"REVOLUT_API_KEY": "k"}))
	if want := filepath.Join(dir, "revolut-mcp", "exports"); c.ExportDir != want {
		t.Fatalf("got %q want %q", c.ExportDir, want)
	}
}

func TestLoadDraftGateMatrix(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr bool
		enabled bool
	}{
		{"disabled no write key", map[string]string{}, false, false},
		{"disabled explicit 0", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "0"}, false, false},
		{"enabled without key", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "1"}, true, false},
		{"enabled same key", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "1", "REVOLUT_WRITE_API_KEY": "k"}, true, false},
		{"enabled sandbox distinct", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "1", "REVOLUT_WRITE_API_KEY": "w"}, false, true},
		{"production no flag", map[string]string{"REVOLUT_ENV": "production", "REVOLUT_ENABLE_PAYMENT_DRAFTS": "1", "REVOLUT_WRITE_API_KEY": "w"}, true, false},
		{"production with flag", map[string]string{"REVOLUT_ENV": "production", "REVOLUT_ENABLE_PAYMENT_DRAFTS": "1", "REVOLUT_WRITE_API_KEY": "w", "REVOLUT_ALLOW_PRODUCTION_WRITES": "1"}, false, true},
		{"true rejected", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "true", "REVOLUT_WRITE_API_KEY": "w"}, true, false},
		{"yes rejected", map[string]string{"REVOLUT_ENABLE_PAYMENT_DRAFTS": "yes", "REVOLUT_WRITE_API_KEY": "w"}, true, false},
		{"bad prod flag rejected", map[string]string{"REVOLUT_ALLOW_PRODUCTION_WRITES": "true"}, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]string{"REVOLUT_API_KEY": "k"}
			for k, v := range tc.env {
				m[k] = v
			}
			c, err := Load(env(m))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if err != nil {
				if strings.Contains(err.Error(), "REVOLUT_API_KEY=") || strings.Contains(err.Error(), "w\"") {
					t.Fatalf("error leaks key: %v", err)
				}
				return
			}
			if c.EnableDrafts != tc.enabled {
				t.Fatalf("EnableDrafts=%v", c.EnableDrafts)
			}
		})
	}
}

func TestWriteKeyRedacted(t *testing.T) {
	const wk = "write-secret-xyz"
	c, err := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_WRITE_API_KEY": wk}))
	if err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprintf("%v %+v %#v", c, c, c)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "cfg", c, "wk", c.WriteKey)
	if strings.Contains(out, wk) || strings.Contains(buf.String(), wk) {
		t.Fatalf("write key leaked: %s %s", out, buf.String())
	}
}

func TestPolicyPathDefaultAndOverride(t *testing.T) {
	c, _ := Load(env(map[string]string{"REVOLUT_API_KEY": "k", "REVOLUT_MCP_POLICY": "/tmp/p.json"}))
	if c.PolicyPath != "/tmp/p.json" {
		t.Fatalf("got %q", c.PolicyPath)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	c, _ = Load(env(map[string]string{"REVOLUT_API_KEY": "k"}))
	if c.PolicyPath != filepath.Join(dir, "revolut-mcp", "policy.json") {
		t.Fatalf("got %q", c.PolicyPath)
	}
}

func TestSigningKeyPaths(t *testing.T) {
	env := map[string]string{"REVOLUT_API_KEY": "r"}
	get := func(k string) string { return env[k] }
	c, err := Load(get)
	if err != nil || c.SigningKeyPath != "" || c.WriteSigningKeyPath != "" {
		t.Fatal("unset must stay unsigned", err)
	}
	env["REVOLUT_SIGNING_KEY_PATH"] = "/a"
	env["REVOLUT_WRITE_SIGNING_KEY_PATH"] = "/b"
	if c, err = Load(get); err != nil || c.SigningKeyPath != "/a" || c.WriteSigningKeyPath != "/b" {
		t.Fatal(c.SigningKeyPath, c.WriteSigningKeyPath, err)
	}
}
