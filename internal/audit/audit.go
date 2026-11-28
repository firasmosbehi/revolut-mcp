// ponytail: JSONL file; move to SQLite store when Phase 2 adds it.

// Package audit writes an append-only JSONL log of every tool call.
package audit

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/redact"
)

// Log is an append-only audit log. Safe for concurrent use.
type Log struct {
	mu sync.Mutex
	f  *os.File
}

type entry struct {
	TS     string `json:"ts"`
	Tool   string `json:"tool"`
	Args   any    `json:"args"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// Result holds selected identifiers of what a call produced, never its output.
	Result map[string]string `json:"result,omitempty"`
}

// Open creates the parent directory (0700) and the file (0600) if needed.
// An existing file with looser permissions is chmodded to 0600.
func Open(path string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit: create dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("audit: open %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("audit: chmod %s: %w", path, err)
	}
	return &Log{f: f}, nil
}

// Record appends one JSON line. It never panics and returns nothing: on
// failure it reports to the slog default logger (stderr) and carries on,
// because stdout carries the MCP protocol.
func (l *Log) Record(tool string, args map[string]any, status string, err error, result ...map[string]string) {
	e := entry{
		TS:     time.Now().UTC().Format(time.RFC3339),
		Tool:   redact.MaskIBANs(tool),
		Args:   redactValue(roundTrip(args)),
		Status: status,
	}
	if err != nil {
		e.Error = redact.MaskIBANs(err.Error())
	}
	if len(result) > 0 {
		e.Result = result[0] // validated ids only, chosen by the caller
	}
	line, merr := json.Marshal(e)
	if merr != nil {
		slog.Error("audit: marshal failed", "tool", tool, "err", merr)
		return
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, werr := l.f.Write(line); werr != nil {
		slog.Error("audit: write failed", "tool", tool, "err", werr)
	}
}

// Close closes the underlying file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.f.Close(); err != nil {
		return fmt.Errorf("audit: close: %w", err)
	}
	return nil
}

// roundTrip normalises args to plain JSON types (so typed slices and structs
// are walked too). On failure it returns a marker; the line is still written.
func roundTrip(args map[string]any) any {
	b, err := json.Marshal(args)
	if err != nil {
		return map[string]any{"_unloggable": true}
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return map[string]any{"_unloggable": true}
	}
	return v
}

// redactValue returns a copy of v with IBAN-shaped strings masked. The
// caller's maps and slices are never modified.
func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[redact.MaskIBANs(k)] = redactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactValue(val)
		}
		return out
	case string:
		return redact.MaskIBANs(x)
	default:
		return v
	}
}
