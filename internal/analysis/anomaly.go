package analysis

import (
	"fmt"
	"sort"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

type Anomaly struct {
	TxID, AccountID, Rule, Reason, Currency string
	Amount                                  decimal.Decimal // positive
	CreatedAt                               time.Time
}

func median(xs []decimal.Decimal) decimal.Decimal {
	s := append([]decimal.Decimal(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i].LessThan(s[j]) })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1].Add(s[n/2]).Div(decimal.NewFromInt(2))
}

func mad(xs []decimal.Decimal, med decimal.Decimal) decimal.Decimal {
	d := make([]decimal.Decimal, len(xs))
	for i, x := range xs {
		d[i] = x.Sub(med).Abs()
	}
	return median(d)
}

func sameTx(a, b store.Tx) bool { return a.ID == b.ID && a.AccountID == b.AccountID }

// before orders by time, then (ID, AccountID), so ties have a single "earlier" row.
func before(a, b store.Tx) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	if a.ID != b.ID {
		return a.ID < b.ID
	}
	return a.AccountID < b.AccountID
}

// DetectAnomalies applies the large_amount, new_merchant_large and duplicate_charge
// rules to spend rows in [from, to), using all of txs as baseline. Never mixes currencies.
// ponytail: O(n*m) rescans per candidate; index by group if histories get large.
func DetectAnomalies(txs []store.Tx, from, to time.Time) []Anomaly {
	var spend []store.Tx
	for _, t := range txs {
		if IsSpend(t) {
			spend = append(spend, t)
		}
	}
	var out []Anomaly
	for _, c := range spend {
		if !from.IsZero() && c.CreatedAt.Before(from) || !to.IsZero() && !c.CreatedAt.Before(to) {
			continue
		}
		key, x := MerchantKey(c), c.Amount.Abs()
		var grp, cur []decimal.Decimal // others, absolute amounts
		first := true
		for _, o := range spend {
			if sameTx(o, c) {
				continue
			}
			if o.Currency == c.Currency {
				cur = append(cur, o.Amount.Abs())
				if MerchantKey(o) == key {
					grp = append(grp, o.Amount.Abs())
				}
			}
			if MerchantKey(o) == key && before(o, c) {
				first = false
			}
		}
		add := func(rule, reason string) {
			out = append(out, Anomaly{TxID: c.ID, AccountID: c.AccountID, Rule: rule, Reason: reason,
				Currency: c.Currency, Amount: x, CreatedAt: c.CreatedAt.UTC()})
		}

		base, scope := grp, "this merchant"
		if len(base) < 5 {
			base, scope = cur, "all merchants"
		}
		minN := 5
		if scope == "all merchants" {
			minN = 10
		}
		if len(base) >= minN {
			med := median(base)
			if x.GreaterThan(med.Add(mad(base, med).Mul(decimal.NewFromInt(5)))) && x.GreaterThanOrEqual(med.Mul(decimal.NewFromInt(2))) {
				add("large_amount", fmt.Sprintf("%s %s is far above the usual %s %s for %s (%d past charges).",
					x, c.Currency, med, c.Currency, scope, len(base)))
			}
		}
		if first && len(cur) >= 10 {
			med := median(cur)
			if x.GreaterThanOrEqual(med.Mul(decimal.NewFromInt(3))) {
				add("new_merchant_large", fmt.Sprintf("First charge at this merchant is %s %s, at least 3x the median %s %s.",
					x, c.Currency, med, c.Currency))
			}
		}
		for _, o := range spend {
			if !sameTx(o, c) && o.Currency == c.Currency && MerchantKey(o) == key && o.Amount.Equal(c.Amount) &&
				before(o, c) && !o.CreatedAt.Before(c.CreatedAt.Add(-24*time.Hour)) {
				add("duplicate_charge", fmt.Sprintf("Same amount %s %s at the same merchant within 24 hours of transaction %s.",
					x, c.Currency, o.ID))
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].TxID < out[j].TxID
	})
	return out
}
