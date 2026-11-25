package analysis

import (
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

func series(amt, cur, m string, start time.Time, gaps ...int) []store.Tx {
	out := []store.Tx{tx(amt, cur, m, start.Format(time.RFC3339))}
	d := start
	for _, g := range gaps {
		d = d.AddDate(0, 0, g)
		out = append(out, tx(amt, cur, m, d.Format(time.RFC3339)))
	}
	return out
}

var t0 = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

func TestRecurringMonthly(t *testing.T) {
	r := FindRecurring(series("-9.99", "GBP", "Netflix", t0, 30, 31, 29, 30, 31), 0)
	if len(r) != 1 || r[0].Cadence != "monthly" || r[0].Count != 6 || r[0].Amount.String() != "9.99" || r[0].Key != "netflix" {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringWeekly(t *testing.T) {
	r := FindRecurring(series("-3", "GBP", "Gym", t0, 7, 7, 7), 0)
	if len(r) != 1 || r[0].Cadence != "weekly" || r[0].IntervalDays != 7 {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringRejectsIrregular(t *testing.T) {
	if r := FindRecurring(series("-3", "GBP", "x", t0, 3, 40, 9, 100), 0); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringRejectsVariableAmount(t *testing.T) {
	var txs []store.Tx
	for i, a := range []string{"-10", "-50", "-11", "-90"} {
		txs = append(txs, tx(a, "GBP", "x", t0.AddDate(0, 0, 30*i).Format(time.RFC3339)))
	}
	if r := FindRecurring(txs, 0); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringNeedsMinOccurrences(t *testing.T) {
	txs := series("-10", "GBP", "x", t0, 30)
	if r := FindRecurring(txs, 3); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
	if r := FindRecurring(txs, 2); len(r) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringSeparatesCurrencies(t *testing.T) {
	txs := append(series("-10", "GBP", "x", t0, 30, 30), series("-10", "EUR", "x", t0, 30, 30)...)
	r := FindRecurring(txs, 0)
	if len(r) != 2 || r[0].Currency != "EUR" || r[1].Currency != "GBP" || r[0].Count != 3 {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringNextExpected(t *testing.T) {
	r := FindRecurring(series("-10", "GBP", "x", t0, 30, 30), 0)
	want := t0.AddDate(0, 0, 60).AddDate(0, 0, 30)
	if len(r) != 1 || !r[0].LastSeen.Equal(t0.AddDate(0, 0, 60)) || !r[0].NextExpected.Equal(want) {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringIgnoresNonSpend(t *testing.T) {
	txs := series("-10", "GBP", "x", t0, 30, 30)
	for i := range txs {
		txs[i].State = "pending"
	}
	if r := FindRecurring(txs, 0); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
}
