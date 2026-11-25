// Package analysis holds pure functions over cached transactions. No I/O.
package analysis

import (
	"fmt"
	"sort"
	"strings"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

// IsSpend: completed, negative, not an own-account transfer.
func IsSpend(t store.Tx) bool {
	return t.State == "completed" && t.Amount.IsNegative() && t.Type != "transfer"
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func MerchantKey(t store.Tx) string {
	if k := norm(t.Merchant); k != "" {
		return k
	}
	if k := norm(t.Counterparty); k != "" {
		return k
	}
	return "(unknown)"
}

type SpendGroup struct {
	Key, Currency string
	Total         decimal.Decimal // positive
	Count         int
}

func SpendingSummary(txs []store.Tx, groupBy string, top int) ([]SpendGroup, error) {
	if groupBy != "month" && groupBy != "merchant" {
		return nil, fmt.Errorf("group_by must be \"month\" or \"merchant\", got %q", groupBy)
	}
	type gk struct{ key, cur string }
	m := map[gk]*SpendGroup{}
	for _, t := range txs {
		if !IsSpend(t) {
			continue
		}
		k := gk{MerchantKey(t), t.Currency}
		if groupBy == "month" {
			k.key = t.CreatedAt.UTC().Format("2006-01")
		}
		g := m[k]
		if g == nil {
			g = &SpendGroup{Key: k.key, Currency: k.cur}
			m[k] = g
		}
		g.Total = g.Total.Add(t.Amount.Neg())
		g.Count++
	}
	out := make([]SpendGroup, 0, len(m))
	for _, g := range m {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if groupBy == "month" {
			if a.Key != b.Key {
				return a.Key < b.Key
			}
			return a.Currency < b.Currency
		}
		if a.Currency != b.Currency {
			return a.Currency < b.Currency
		}
		if c := a.Total.Cmp(b.Total); c != 0 {
			return c > 0
		}
		return a.Key < b.Key
	})
	if top > 0 && groupBy == "merchant" {
		kept, n, cur := out[:0], 0, ""
		for _, g := range out {
			if g.Currency != cur {
				cur, n = g.Currency, 0
			}
			if n++; n <= top {
				kept = append(kept, g)
			}
		}
		out = kept
	}
	return out, nil
}
