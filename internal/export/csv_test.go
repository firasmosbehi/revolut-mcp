package export

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

func TestSafeCell(t *testing.T) {
	for _, s := range []string{`=HYPERLINK("http://x","y")`, "+cmd", "@SUM(A1)", "-2+3", "\tx", "\rx"} {
		if got := SafeCell(s); got != "'"+s {
			t.Errorf("SafeCell(%q)=%q", s, got)
		}
	}
	for _, s := range []string{"Netflix", "ok=fine", ""} {
		if got := SafeCell(s); got != s {
			t.Errorf("SafeCell(%q)=%q", s, got)
		}
	}
}

func tx(merchant string) store.Tx {
	return store.Tx{ID: "t1", AccountID: "a1", Type: "card_payment", State: "completed",
		CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Amount: decimal.RequireFromString("-12.5"),
		Currency: "GBP", Fee: decimal.Zero, Merchant: merchant}
}

func TestWriteCSVNeutralisesFormulas(t *testing.T) {
	var b bytes.Buffer
	if err := WriteCSV(&b, []store.Tx{tx("=1+1")}); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&b).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if rows[1][8] != "'=1+1" || rows[1][5] != "-12.5" || rows[1][2] != "2026-01-02T03:04:05Z" {
		t.Fatalf("row=%v", rows[1])
	}
}

func TestWriteCSVRowCap(t *testing.T) {
	if err := WriteCSV(&bytes.Buffer{}, make([]store.Tx, MaxRows+1)); err == nil {
		t.Fatal("want error")
	}
}

func TestWriteCSVRoundTripsCommasAndQuotes(t *testing.T) {
	var b bytes.Buffer
	m := `Shop, "Big" Ltd`
	if err := WriteCSV(&b, []store.Tx{tx(m)}); err != nil {
		t.Fatal(err)
	}
	rows, _ := csv.NewReader(&b).ReadAll()
	if rows[1][8] != m {
		t.Fatalf("got %q", rows[1][8])
	}
}

func TestWriteFileModeAndName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p1, err := WriteFile(dir, []store.Tx{tx("a")}, now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := WriteFile(dir, nil, now)
	if err != nil || p1 == p2 {
		t.Fatalf("p2=%s err=%v", p2, err)
	}
	if !regexp.MustCompile(`^transactions-20260102T030405Z-[0-9a-f]{8}\.csv$`).MatchString(filepath.Base(p1)) {
		t.Fatal(p1)
	}
	st, _ := os.Stat(p1)
	if st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatal(di.Mode())
	}
	if !strings.HasPrefix(p1, dir) {
		t.Fatal(p1)
	}
}
