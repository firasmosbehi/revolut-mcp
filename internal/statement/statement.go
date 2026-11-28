// Package statement parses a Revolut Business transaction statement exported as
// CSV. Columns are found by their English header names. The format has no
// official specification, so anything unexpected is an error, never a guess.
package statement

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/redact"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

const maxRows = 200000

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

var required = []string{"Date started (UTC)", "ID", "Type", "Description", "Payment currency", "Amount"}

// Parse returns the transactions in r. Account ids are "csv:<Account column>"
// (the currency when that column is absent). Columns not listed here, such as
// IBANs and card numbers, are never read. Errors name the line and column but
// never the cell value, which may be sensitive.
func Parse(r io.Reader) ([]store.Tx, error) {
	cr := csv.NewReader(r) // every row must have as many fields as the header
	head, err := cr.Read()
	if err != nil {
		return nil, errors.New("statement: cannot read the CSV header")
	}
	col := map[string]int{}
	for i, h := range head {
		h = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
		if _, dup := col[h]; dup {
			return nil, errors.New("statement: a column header appears twice")
		}
		col[h] = i
	}
	var missing []string
	for _, c := range required {
		if _, ok := col[c]; !ok {
			missing = append(missing, c)
		}
	}
	_, hasState := col["State"]
	_, hasDone := col["Date completed (UTC)"]
	if !hasState && !hasDone {
		missing = append(missing, "State or Date completed (UTC)")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("statement: not a supported Revolut Business statement, missing columns: %s (export it with the language set to English)", strings.Join(missing, ", "))
	}

	var out []store.Tx
	seen := map[[2]string]int{}
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("statement: %w", err) // csv errors carry positions, not content
		}
		get := func(name string) string {
			if i, ok := col[name]; ok {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		t, err := toTx(get, hasState)
		if err != nil {
			return nil, fmt.Errorf("statement: line %d: %w", line, err)
		}
		k := [2]string{t.ID, t.AccountID}
		if i, dup := seen[k]; dup {
			if !same(out[i], t) {
				return nil, fmt.Errorf("statement: line %d: same ID and account as an earlier line but different data", line)
			}
			continue
		}
		if len(out) == maxRows {
			return nil, fmt.Errorf("statement: more than %d rows; export a shorter period", maxRows)
		}
		seen[k] = len(out)
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, errors.New("statement: no transactions")
	}
	return out, nil
}

func same(a, b store.Tx) bool {
	return a.Type == b.Type && a.State == b.State && a.CreatedAt.Equal(b.CreatedAt) && a.Amount.Equal(b.Amount) &&
		a.Currency == b.Currency && a.Fee.Equal(b.Fee) && a.Merchant == b.Merchant &&
		a.Reference == b.Reference && a.Counterparty == b.Counterparty
}

func toTx(get func(string) string, hasState bool) (store.Tx, error) {
	t := store.Tx{
		ID:        redact.CleanText(get("ID")),
		Type:      strings.ToLower(redact.CleanText(get("Type"))),
		Currency:  get("Payment currency"),
		Reference: redact.CleanText(get("Reference")),
	}
	if t.ID == "" || t.Type == "" {
		return t, errors.New("ID and Type must not be empty")
	}
	if !currencyRe.MatchString(t.Currency) {
		return t, errors.New("Payment currency is not a 3-letter code")
	}
	account := redact.CleanText(get("Account"))
	if account == "" {
		account = t.Currency
	}
	t.AccountID = "csv:" + account

	started := get("Date started (UTC)")
	var err error
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02", time.RFC3339} {
		if t.CreatedAt, err = time.Parse(layout, started); err == nil {
			break
		}
	}
	if err != nil {
		return t, errors.New("Date started (UTC) is not YYYY-MM-DD or YYYY-MM-DD HH:MM:SS")
	}
	t.CreatedAt = t.CreatedAt.UTC()

	if t.Amount, err = decimal.NewFromString(get("Amount")); err != nil {
		return t, errors.New("Amount is not a plain decimal number")
	}
	if fee := get("Fee"); fee != "" {
		if t.Fee, err = decimal.NewFromString(fee); err != nil {
			return t, errors.New("Fee is not a plain decimal number")
		}
	}

	switch {
	case hasState:
		if t.State = strings.ToLower(redact.CleanText(get("State"))); t.State == "" {
			return t, errors.New("State is empty")
		}
	case get("Date completed (UTC)") != "":
		t.State = "completed"
	default:
		t.State = "pending"
	}

	// Same split as the API: card payments name a merchant, the rest a counterparty.
	if d := redact.CleanText(get("Description")); t.Type == "card_payment" {
		t.Merchant = d
	} else {
		t.Counterparty = d
	}
	return t, nil
}
