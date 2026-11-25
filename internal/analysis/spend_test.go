package analysis

import (
	"testing"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

func tx(amt, cur, merchant, ts string) store.Tx {
	at, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return store.Tx{ID: merchant + ts, AccountID: "a", Type: "card_payment", State: "completed",
		CreatedAt: at, Amount: decimal.RequireFromString(amt), Currency: cur, Merchant: merchant}
}

func TestIsSpend(t *testing.T) {
	cases := []struct {
		state, typ, amt string
		want            bool
	}{
		{"completed", "card_payment", "-1", true},
		{"completed", "transfer", "-1", false},
		{"completed", "card_payment", "1", false},
		{"completed", "card_payment", "0", false},
		{"pending", "card_payment", "-1", false},
		{"declined", "card_payment", "-1", false},
		{"reverted", "card_payment", "-1", false},
	}
	for _, c := range cases {
		x := tx(c.amt, "GBP", "m", "2026-01-01T00:00:00Z")
		x.State, x.Type = c.state, c.typ
		if got := IsSpend(x); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestSpendingSummaryByMonth(t *testing.T) {
	g, err := SpendingSummary([]store.Tx{
		tx("-10", "GBP", "a", "2026-01-31T23:59:59Z"),
		tx("-5.50", "GBP", "a", "2026-02-01T00:00:00Z"),
		tx("-1", "GBP", "a", "2026-02-15T00:00:00Z"),
	}, "month", 0)
	if err != nil || len(g) != 2 {
		t.Fatalf("%v %v", g, err)
	}
	if g[0].Key != "2026-01" || !g[0].Total.Equal(decimal.NewFromInt(10)) || g[0].Count != 1 {
		t.Errorf("%+v", g[0])
	}
	if g[1].Key != "2026-02" || g[1].Total.String() != "6.5" || g[1].Count != 2 {
		t.Errorf("%+v", g[1])
	}
}

func TestSpendingSummaryByMerchantTop(t *testing.T) {
	g, _ := SpendingSummary([]store.Tx{
		tx("-1", "GBP", "Small", "2026-01-01T00:00:00Z"),
		tx("-9", "GBP", "  BIG   Shop ", "2026-01-01T00:00:00Z"),
		tx("-4", "GBP", "big shop", "2026-01-02T00:00:00Z"),
		tx("-5", "GBP", "Mid", "2026-01-01T00:00:00Z"),
	}, "merchant", 2)
	if len(g) != 2 || g[0].Key != "big shop" || g[0].Total.String() != "13" || g[1].Key != "mid" {
		t.Errorf("%+v", g)
	}
}

func TestSpendingSummarySeparatesCurrencies(t *testing.T) {
	g, _ := SpendingSummary([]store.Tx{
		tx("-10", "GBP", "Shop", "2026-01-01T00:00:00Z"),
		tx("-20", "EUR", "Shop", "2026-01-01T00:00:00Z"),
	}, "merchant", 0)
	if len(g) != 2 || g[0].Currency != "EUR" || g[1].Currency != "GBP" ||
		g[0].Total.String() != "20" || g[1].Total.String() != "10" {
		t.Errorf("%+v", g)
	}
}

func TestSpendingSummaryIgnoresTransfersAndPending(t *testing.T) {
	a := tx("-10", "GBP", "x", "2026-01-01T00:00:00Z")
	a.Type = "transfer"
	b := tx("-10", "GBP", "x", "2026-01-01T00:00:00Z")
	b.State = "pending"
	g, err := SpendingSummary([]store.Tx{a, b, tx("5", "GBP", "x", "2026-01-01T00:00:00Z")}, "month", 0)
	if err != nil || len(g) != 0 {
		t.Errorf("%+v %v", g, err)
	}
}

func TestSpendingSummaryRejectsBadGroupBy(t *testing.T) {
	if _, err := SpendingSummary(nil, "day", 0); err == nil {
		t.Error("want error")
	}
}

func TestMerchantKeyFallbacks(t *testing.T) {
	if k := MerchantKey(store.Tx{Counterparty: " A  B "}); k != "a b" {
		t.Error(k)
	}
	if k := MerchantKey(store.Tx{}); k != "(unknown)" {
		t.Error(k)
	}
}
