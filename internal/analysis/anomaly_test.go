package analysis

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

var (
	a0   = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	aTo  = a0.AddDate(0, 0, 400)
	aAll = time.Time{}
)

// hist returns n charges of amt for merchant, one per 2 days from a0, with distinct IDs.
func hist(amt, cur, m string, n int) []store.Tx {
	var out []store.Tx
	for i := 0; i < n; i++ {
		t := tx(amt, cur, m, a0.AddDate(0, 0, 2*i).Format(time.RFC3339))
		t.ID = fmt.Sprintf("%s-%s-%d", m, cur, i)
		out = append(out, t)
	}
	return out
}

func late(amt, cur, m string, days int) store.Tx {
	t := tx(amt, cur, m, a0.AddDate(0, 0, days).Format(time.RFC3339))
	t.ID = "late-" + m + "-" + amt
	return t
}

func rules(as []Anomaly) string {
	var s []string
	for _, a := range as {
		s = append(s, a.Rule+":"+a.TxID)
	}
	return strings.Join(s, ",")
}

func TestLargeAmountFlagged(t *testing.T) {
	txs := append(hist("-10", "GBP", "cafe", 6), late("-100", "GBP", "cafe", 100))
	as := DetectAnomalies(txs, aAll, aTo)
	if len(as) != 1 || as[0].Rule != "large_amount" || as[0].Amount.String() != "100" || !strings.Contains(as[0].Reason, "100") {
		t.Fatalf("%s %+v", rules(as), as)
	}
}

func TestLargeAmountNotFlaggedWhenNormal(t *testing.T) {
	txs := append(hist("-10", "GBP", "cafe", 6), late("-11", "GBP", "cafe", 100))
	if as := DetectAnomalies(txs, aAll, aTo); len(as) != 0 {
		t.Fatalf("%+v", as)
	}
}

func TestLargeAmountZeroMADUsesTwiceMedian(t *testing.T) {
	// MAD is 0: 19 is under 2x median, 20 is not.
	if as := DetectAnomalies(append(hist("-10", "GBP", "cafe", 6), late("-19", "GBP", "cafe", 100)), aAll, aTo); len(as) != 0 {
		t.Fatalf("19: %+v", as)
	}
	if as := DetectAnomalies(append(hist("-10", "GBP", "cafe", 6), late("-20", "GBP", "cafe", 100)), aAll, aTo); len(as) != 1 {
		t.Fatalf("20: %+v", as)
	}
}

func TestNeedsEnoughHistory(t *testing.T) {
	// 4 others for the merchant, 4 in the currency: no check at all.
	txs := append(hist("-10", "GBP", "cafe", 4), late("-500", "GBP", "cafe", 100))
	if as := DetectAnomalies(txs, aAll, aTo); len(as) != 0 {
		t.Fatalf("%+v", as)
	}
	// Currency fallback: 10 others spread over merchants, candidate merchant has none of its own.
	var txs2 []store.Tx
	for i := 0; i < 10; i++ {
		txs2 = append(txs2, hist("-10", "GBP", fmt.Sprintf("m%d", i), 1)...)
	}
	txs2 = append(txs2, late("-50", "GBP", "known", 100), late("-10", "GBP", "known", 50))
	got := rules(DetectAnomalies(txs2, a0.AddDate(0, 0, 90), aTo))
	if got != "large_amount:late-known--50" {
		t.Fatalf("%s", got)
	}
}

func TestNewMerchantLarge(t *testing.T) {
	var txs []store.Tx
	for i := 0; i < 10; i++ {
		txs = append(txs, hist("-10", "GBP", fmt.Sprintf("m%d", i), 1)...)
	}
	txs = append(txs, late("-30", "GBP", "fresh", 100))
	as := DetectAnomalies(txs, a0.AddDate(0, 0, 90), aTo)
	// The currency-wide fallback also flags it as large_amount; both rules fire.
	if rules(as) != "large_amount:late-fresh--30,new_merchant_large:late-fresh--30" {
		t.Fatalf("%s", rules(as))
	}
	// A second visit to the same merchant is no longer new.
	again := late("-30", "GBP", "fresh", 101)
	again.ID = "again"
	txs = append(txs, again)
	if got := rules(DetectAnomalies(txs, a0.AddDate(0, 0, 101), aTo)); strings.Contains(got, "new_merchant") || !strings.Contains(got, "again") {
		t.Fatalf("%s", got)
	}
}

func TestDuplicateCharge(t *testing.T) {
	first := late("-25", "GBP", "shop", 10)
	first.ID = "first"
	dup := late("-25", "GBP", "shop", 10)
	dup.ID, dup.CreatedAt = "dup", first.CreatedAt.Add(2*time.Hour)
	far := late("-25", "GBP", "shop", 10)
	far.ID, far.CreatedAt = "far", first.CreatedAt.Add(30*time.Hour)
	as := DetectAnomalies([]store.Tx{first, dup, far}, aAll, aTo)
	if rules(as) != "duplicate_charge:dup" || !strings.Contains(as[0].Reason, "first") {
		t.Fatalf("%s %+v", rules(as), as)
	}
}

func TestOnlyReportsWithinRange(t *testing.T) {
	txs := append(hist("-10", "GBP", "cafe", 6), late("-100", "GBP", "cafe", 100))
	at := a0.AddDate(0, 0, 100)
	if as := DetectAnomalies(txs, at.Add(time.Second), aTo); len(as) != 0 {
		t.Fatalf("from after: %+v", as)
	}
	if as := DetectAnomalies(txs, aAll, at); len(as) != 0 {
		t.Fatalf("to exclusive: %+v", as)
	}
	if as := DetectAnomalies(txs, at, at.Add(time.Second)); len(as) != 1 {
		t.Fatalf("from inclusive: %+v", as)
	}
}

func TestAnomaliesNeverMixCurrencies(t *testing.T) {
	// EUR history is huge; a 100 GBP charge must be judged against GBP only.
	txs := append(hist("-10", "GBP", "cafe", 6), hist("-1000", "EUR", "cafe", 6)...)
	txs = append(txs, late("-100", "GBP", "cafe", 100), late("-1000", "EUR", "cafe", 101))
	as := DetectAnomalies(txs, a0.AddDate(0, 0, 99), aTo)
	if len(as) != 1 || as[0].Currency != "GBP" {
		t.Fatalf("%+v", as)
	}
}

func spreadHist() []store.Tx {
	var out []store.Tx
	for i, amt := range []string{"-5", "-8", "-10", "-10", "-12", "-15"} {
		t := tx(amt, "GBP", "cafe", a0.AddDate(0, 0, 2*i).Format(time.RFC3339))
		t.ID = fmt.Sprintf("spread-%d", i)
		out = append(out, t)
	}
	return out
}

func TestLargeAmountUsesMAD(t *testing.T) {
	// median 10, MAD 2 (even count): bound is 10+5*2=20, above the 2x-median floor of 20.
	from := a0.AddDate(0, 0, 50)
	if as := DetectAnomalies(append(spreadHist(), late("-20", "GBP", "cafe", 100)), from, aTo); len(as) != 0 {
		t.Fatalf("20 is not above the MAD bound: %+v", as)
	}
	if as := DetectAnomalies(append(spreadHist(), late("-21", "GBP", "cafe", 100)), from, aTo); len(as) != 1 || as[0].Rule != "large_amount" {
		t.Fatalf("21: %+v", as)
	}
}

func TestMedianMADEvenCount(t *testing.T) {
	xs := []decimal.Decimal{decimal.NewFromInt(15), decimal.NewFromInt(5), decimal.NewFromInt(10), decimal.NewFromInt(12), decimal.NewFromInt(8), decimal.NewFromInt(10)}
	m := median(xs)
	if !m.Equal(decimal.NewFromInt(10)) || !mad(xs, m).Equal(decimal.NewFromInt(2)) {
		t.Fatalf("median %s mad %s", m, mad(xs, m))
	}
	if g := median(xs[:4]); !g.Equal(decimal.NewFromInt(11)) { // sorted 5,10,12,15
		t.Fatalf("median %s", g)
	}
}
