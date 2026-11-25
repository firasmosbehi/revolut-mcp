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
