package analysis

import (
	"sort"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/store"
	"github.com/shopspring/decimal"
)

type Recurring struct {
	Key, Currency, Cadence string
	Amount                 decimal.Decimal // median, positive
	IntervalDays, Count    int
	LastSeen, NextExpected time.Time
}

var cadences = []struct {
	name   string
	lo, hi int
}{{"weekly", 6, 8}, {"biweekly", 13, 15}, {"monthly", 27, 33}, {"quarterly", 85, 95}, {"yearly", 355, 375}}

func day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// FindRecurring detects fixed-cadence, similar-amount spend per (merchant, currency).
// minOccurrences <= 0 means 3.
func FindRecurring(txs []store.Tx, minOccurrences int) []Recurring {
	if minOccurrences <= 0 {
		minOccurrences = 3
	}
	type gk struct{ key, cur string }
	groups := map[gk][]store.Tx{}
	for _, t := range txs {
		if IsSpend(t) {
			k := gk{MerchantKey(t), t.Currency}
			groups[k] = append(groups[k], t)
		}
	}
	var out []Recurring
	for k, g := range groups {
		if len(g) < minOccurrences || len(g) < 2 {
			continue
		}
		sort.SliceStable(g, func(i, j int) bool { return g[i].CreatedAt.Before(g[j].CreatedAt) })
		gaps := make([]int, 0, len(g)-1)
		for i := 1; i < len(g); i++ {
			gaps = append(gaps, int(day(g[i].CreatedAt).Sub(day(g[i-1].CreatedAt)).Hours()/24))
		}
		sorted := append([]int(nil), gaps...)
		sort.Ints(sorted)
		med := sorted[len(sorted)/2]
		if len(sorted)%2 == 0 {
			med = (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
		}
		cadence, lo, hi := "", 0, 0
		for _, c := range cadences {
			if med >= c.lo && med <= c.hi {
				cadence, lo, hi = c.name, c.lo, c.hi
			}
		}
		if cadence == "" || !atLeast80(len(gaps), func(i int) bool { return gaps[i] >= lo && gaps[i] <= hi }) {
			continue
		}
		amts := make([]decimal.Decimal, len(g))
		for i, t := range g {
			amts[i] = t.Amount.Abs()
		}
		sort.Slice(amts, func(i, j int) bool { return amts[i].LessThan(amts[j]) })
		m := amts[len(amts)/2]
		if len(amts)%2 == 0 {
			m = amts[len(amts)/2-1].Add(amts[len(amts)/2]).Div(decimal.NewFromInt(2))
		}
		tol := m.Mul(decimal.RequireFromString("0.1"))
		if !atLeast80(len(g), func(i int) bool { return g[i].Amount.Abs().Sub(m).Abs().LessThanOrEqual(tol) }) {
			continue
		}
		last := g[len(g)-1].CreatedAt.UTC()
		out = append(out, Recurring{Key: k.key, Currency: k.cur, Cadence: cadence, Amount: m,
			IntervalDays: med, Count: len(g), LastSeen: last, NextExpected: last.AddDate(0, 0, med)})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Currency != b.Currency {
			return a.Currency < b.Currency
		}
		if c := a.Amount.Cmp(b.Amount); c != 0 {
			return c > 0
		}
		return a.Key < b.Key
	})
	return out
}

func atLeast80(n int, ok func(i int) bool) bool {
	c := 0
	for i := 0; i < n; i++ {
		if ok(i) {
			c++
		}
	}
	return c*10 >= n*8
}
