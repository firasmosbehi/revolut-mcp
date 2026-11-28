package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/firasmosbehi/revolut-mcp/internal/audit"
	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/mcpserver"
	"github.com/firasmosbehi/revolut-mcp/internal/service"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

// Import a statement, then query it through the offline MCP server.
func TestImportThenAnalyseOffline(t *testing.T) {
	dir := t.TempDir()
	csv := filepath.Join(dir, "s.csv")
	if err := os.WriteFile(csv, []byte("Date started (UTC),Date completed (UTC),ID,Type,Description,Payment currency,Amount\n"+
		"2026-04-22,2026-04-22,a1,CARD_PAYMENT,Acme,GBP,-3.50\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"REVOLUT_MCP_IMPORT_DB": filepath.Join(dir, "db", "import.db"),
		"REVOLUT_MCP_AUDIT":     filepath.Join(dir, "a", "audit.jsonl"),
	}
	get := func(k string) string { return env[k] }
	for range 2 { // re-importing must not duplicate
		if err := importStatement(csv, get, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadOffline(get)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := store.Open(cfg.DBPath, "sandbox"); err == nil {
		other.Close()
		t.Fatal("import database opened as a synced database")
	}
	st, err := store.Open(cfg.DBPath, config.ImportEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log, err := audit.Open(cfg.AuditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	ctx := context.Background()
	ct, srvT := mcp.NewInMemoryTransports()
	srv, err := mcpserver.New(service.New(nil).WithStore(st, dir), log).Connect(ctx, srvT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools.Tools {
		names = append(names, tl.Name)
	}
	if got := strings.Join(names, ","); got != "detect_anomalies,export_csv,find_recurring,spending_summary" {
		t.Fatalf("offline tools: %s", got)
	}
	if rs, err := cs.ListResources(ctx, nil); err == nil && len(rs.Resources) != 0 {
		t.Fatal("offline server exposes live resources")
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "spending_summary",
		Arguments: map[string]any{"group_by": "merchant", "from": "2026-04-01", "to": "2026-04-30"}})
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, `{"count":1,"currency":"GBP","key":"acme","total":"3.5"}`) {
		t.Fatal(text)
	}
}

func TestOfflineRefusesPaymentDrafts(t *testing.T) {
	env := map[string]string{"REVOLUT_OFFLINE": "1", "REVOLUT_ENABLE_PAYMENT_DRAFTS": "1"}
	if _, err := config.IsOffline(func(k string) string { return env[k] }); err == nil {
		t.Fatal("accepted")
	}
}

func TestUnknownArgumentsAreRefused(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"import"}, {"--help"}} {
		if err := run(args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
