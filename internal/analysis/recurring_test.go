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

func at(amts []string, m string, gaps ...int) []store.Tx {
	var out []store.Tx
	d := t0
	for i, a := range amts {
		if i > 0 {
			d = d.AddDate(0, 0, gaps[i-1])
		}
		out = append(out, tx(a, "GBP", m, d.Format(time.RFC3339)))
	}
	return out
}

func TestRecurringGapThreshold80(t *testing.T) {
	a := []string{"-10", "-10", "-10", "-10", "-10", "-10"}
	if r := FindRecurring(at(a, "x", 30, 30, 30, 30, 60), 0); len(r) != 1 { // 4/5 = exactly 80%
		t.Fatalf("4/5 matching gaps must be accepted: %+v", r)
	}
	if r := FindRecurring(at(a, "x", 30, 30, 30, 60, 60), 0); len(r) != 0 { // 3/5 = 60%
		t.Fatalf("3/5 matching gaps must be rejected: %+v", r)
	}
}

func TestRecurringAmountThreshold80AndTolerance(t *testing.T) {
	g := []int{30, 30, 30, 30}
	for _, c := range []struct {
		amts []string
		want int
	}{
		{[]string{"-10", "-10", "-10", "-10", "-50"}, 1},       // 80% inside
		{[]string{"-10", "-10", "-10", "-50", "-60"}, 0},       // 60% inside
		{[]string{"-10", "-10", "-11", "-11", "-11"}, 1},       // median 11, 10 is within 10%
		{[]string{"-10", "-10", "-10", "-11.01", "-11.01"}, 0}, // 11.01 just over 10% of median 10, 60% inside
		{[]string{"-10", "-10", "-10", "-11", "-11"}, 1},       // 11 exactly 10% from median 10
	} {
		if r := FindRecurring(at(c.amts, "x", g...), 0); len(r) != c.want {
			t.Errorf("%v: got %d want %d: %+v", c.amts, len(r), c.want, r)
		}
	}
}

func TestRecurringOrderAmountDescThenKey(t *testing.T) {
	var txs []store.Tx
	txs = append(txs, series("-5", "GBP", "a", t0, 30, 30)...)
	txs = append(txs, series("-20", "GBP", "c", t0, 30, 30)...)
	txs = append(txs, series("-20", "GBP", "b", t0, 30, 30)...)
	r := FindRecurring(txs, 0)
	if len(r) != 3 || r[0].Key != "b" || r[1].Key != "c" || r[2].Key != "a" {
		t.Fatalf("%+v", r)
	}
}

func TestRecurringBucketsByUTCDay(t *testing.T) {
	d := time.Date(2026, 1, 5, 23, 30, 0, 0, time.UTC)
	var txs []store.Tx
	for _, ts := range []time.Time{d, d.Add(25*time.Hour).AddDate(0, 0, 6), d.Add(25*time.Hour).AddDate(0, 0, 13)} {
		txs = append(txs, tx("-3", "GBP", "x", ts.Format(time.RFC3339)))
	}
	// Jan 5 23:30 -> Jan 12 00:30 -> Jan 19 00:30: calendar gaps 7,7 (elapsed 6d1h would truncate to 6).
	r := FindRecurring(txs, 0)
	if len(r) != 1 || r[0].IntervalDays != 7 {
		t.Fatalf("%+v", r)
	}
}
