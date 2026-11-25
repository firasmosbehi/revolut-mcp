// Package export writes transactions to local CSV files.
package export

import (
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

const MaxRows = 50000

// SafeCell neutralises spreadsheet formula injection.
func SafeCell(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@' || s[0] == '\t' || s[0] == '\r') {
		return "'" + s
	}
	return s
}

func WriteCSV(w io.Writer, txs []store.Tx) error {
	if len(txs) > MaxRows {
		return fmt.Errorf("export: %d rows exceeds the %d row limit; narrow the date range or filters", len(txs), MaxRows)
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "account_id", "created_at", "type", "state", "amount", "currency", "fee", "merchant", "reference", "counterparty"})
	for _, t := range txs {
		_ = cw.Write([]string{t.ID, t.AccountID, t.CreatedAt.UTC().Format(time.RFC3339), t.Type, t.State,
			t.Amount.String(), t.Currency, t.Fee.String(),
			SafeCell(t.Merchant), SafeCell(t.Reference), SafeCell(t.Counterparty)})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("export: write csv: %w", err)
	}
	return nil
}

func WriteFile(dir string, txs []store.Tx, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("export: create dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("export: chmod dir: %w", err)
	}
	var r [4]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", fmt.Errorf("export: random name: %w", err)
	}
	path := filepath.Join(dir, fmt.Sprintf("transactions-%s-%s.csv", now.UTC().Format("20060102T150405Z"), hex.EncodeToString(r[:])))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("export: create file: %w", err)
	}
	if err := WriteCSV(f, txs); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("export: close file: %w", err)
	}
	return path, nil
}
