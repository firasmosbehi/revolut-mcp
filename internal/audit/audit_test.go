package audit

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTemp(t *testing.T) (*Log, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "audit.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, path
}

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q is not JSON: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecordAppendsJSONL(t *testing.T) {
	l, path := openTemp(t)
	l.Record("list_accounts", map[string]any{"count": 5.0}, "ok", nil)
	l.Record("get_transaction", map[string]any{"id": "abc"}, "error", errors.New("boom"))
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	first, second := lines[0], lines[1]
	if first["tool"] != "list_accounts" || first["status"] != "ok" {
		t.Errorf("first record = %v", first)
	}
	if _, ok := first["error"]; ok {
		t.Errorf("error field should be omitted when err is nil, got %v", first["error"])
	}
	if args, _ := first["args"].(map[string]any); args["count"] != 5.0 {
		t.Errorf("args = %v", first["args"])
	}
	if second["tool"] != "get_transaction" || second["error"] != "boom" {
		t.Errorf("second record = %v", second)
	}
	ts, _ := first["ts"].(string)
	if !strings.HasSuffix(ts, "Z") {
		t.Errorf("ts %q is not UTC RFC3339", ts)
	}
}

func TestFileMode0600(t *testing.T) {
	l, path := openTemp(t)
	l.Record("t", nil, "ok", nil)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("file mode = %o, want 0600", mode)
	}
	dinfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if mode := dinfo.Mode().Perm(); mode != 0o700 {
		t.Errorf("dir mode = %o, want 0700", mode)
	}
}

func TestOpenTightensLooseExistingFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("file mode = %o, want 0600", mode)
	}
}

func TestRecordRedactsIBANLikeArgs(t *testing.T) {
	l, path := openTemp(t)
	args := map[string]any{
		"iban":    "GB33 BUKB 2020 1555 5555 55",
		"nested":  map[string]any{"target": "DE89370400440532013000"},
		"list":    []any{"FR7630006000011234567890189", "not an iban"},
		"count":   3.0,
		"comment": "hello",
	}
	l.Record("draft_payment", args, "ok", nil)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"BUKB", "370400440532013000", "6000011234567890189"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("audit line leaks %q: %s", secret, raw)
		}
	}

	rec := readLines(t, path)[0]
	got, _ := rec["args"].(map[string]any)
	if got["iban"] != "GB33**************5555" {
		t.Errorf("iban = %v", got["iban"])
	}
	nested, _ := got["nested"].(map[string]any)
	if nested["target"] != "DE89"+strings.Repeat("*", 14)+"3000" {
		t.Errorf("nested target = %v", nested["target"])
	}
	list, _ := got["list"].([]any)
	if list[0] != "FR76"+strings.Repeat("*", 19)+"0189" || list[1] != "not an iban" {
		t.Errorf("list = %v", list)
	}
	if got["count"] != 3.0 || got["comment"] != "hello" {
		t.Errorf("non-IBAN values changed: %v", got)
	}
}

func TestRecordDoesNotMutateCallerArgs(t *testing.T) {
	l, _ := openTemp(t)
	args := map[string]any{"iban": "GB33BUKB20201555555555"}
	l.Record("t", args, "ok", nil)
	if args["iban"] != "GB33BUKB20201555555555" {
		t.Errorf("caller args were mutated: %v", args["iban"])
	}
}

func TestRecordMasksIBANsEverywhere(t *testing.T) {
	l, path := openTemp(t)
	const uuid = "ab12cdef-1234-4abc-8def-0123456789ab"
	l.Record("pay DE89370400440532013000", map[string]any{
		"s":    "pay gb33-bukb-2020-1555-5555-55 now",
		"list": []string{"DE89370400440532013000"},
		"id":   uuid,
	}, "error", errors.New("bad iban DE89370400440532013000"))
	_ = l.Close()
	raw, _ := os.ReadFile(path)
	line := string(raw)
	for _, bad := range []string{"BUKB", "bukb", "DE89370400440532013000"} {
		if strings.Contains(line, bad) {
			t.Errorf("leaked %q in %s", bad, line)
		}
	}
	for _, want := range []string{"pay gb33", " now", uuid} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
}

func TestRecordUnloggableArgsStillWritten(t *testing.T) {
	l, path := openTemp(t)
	l.Record("t", map[string]any{"c": make(chan int)}, "ok", nil)
	_ = l.Close()
	lines := readLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	if a, _ := lines[0]["args"].(map[string]any); a["_unloggable"] != true {
		t.Errorf("args = %v", lines[0]["args"])
	}
}

func TestRecordMasksIBANMapKeys(t *testing.T) {
	l, path := openTemp(t)
	l.Record("t", map[string]any{"DE89370400440532013000": 1}, "ok", nil)
	_ = l.Close()
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "DE89370400440532013000") {
		t.Errorf("key leaked: %s", raw)
	}
}
