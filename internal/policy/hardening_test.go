package policy

import (
	"strings"
	"testing"
)

func TestWhitespaceReferenceRejected(t *testing.T) {
	r := req()
	r.Reference = "   "
	if load(t, validJSON).Validate(r, today) == nil {
		t.Fatal("blank reference accepted")
	}
}

func TestCounterpartyMaxPerDay(t *testing.T) {
	if _, ok := load(t, validJSON).CounterpartyDayCap("cp-1", "EUR"); ok {
		t.Fatal("old policy must have no counterparty cap")
	}
	with := func(v string) string {
		return strings.Replace(validJSON, `"label":"Free"`, `"label":"Free","max_per_day":`+v, 1)
	}
	p := load(t, with(`{"EUR":"100"}`))
	if c, ok := p.CounterpartyDayCap("cp-2", "EUR"); !ok || c.String() != "100" {
		t.Fatal(c, ok)
	}
	for _, bad := range []string{`{"EUR":"0"}`, `{"EUR":"x"}`, `{"eur":"1"}`, `{"GBP":"1"}`, `{"EUR":1}`, `{}`} {
		if _, err := Load(write(t, with(bad))); err == nil {
			t.Error("accepted", bad)
		}
	}
}
