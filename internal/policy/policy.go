// Package policy loads the human-owned payment draft policy and validates
// draft requests against it. The policy is read once and never reloaded.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/securefile"
)

type Counterparty struct {
	Label, AccountID string
	MaxPerDay        map[string]decimal.Decimal // optional rolling-24h cap per currency
}

type Policy struct {
	AllowedCounterparties map[string]Counterparty
	AllowedSourceAccounts []string
	MaxPerPayment         map[string]decimal.Decimal
	MaxPerDay             map[string]decimal.Decimal
	MaxOpenDrafts         int
	MaxScheduleDays       int
	ReferenceMaxLen       int
}

type DraftRequest struct {
	AccountID, CounterpartyID, Currency, Reference string
	Amount                                         decimal.Decimal
	ScheduleFor                                    *time.Time
}

var (
	currencyRE  = regexp.MustCompile(`^[A-Z]{3}$`)
	referenceRE = regexp.MustCompile(`^[A-Za-z0-9 .,/#:_-]+$`)
)

type fileFormat struct {
	Counterparties []struct {
		ID        string            `json:"id"`
		Label     string            `json:"label"`
		AccountID string            `json:"account_id"`
		MaxPerDay map[string]string `json:"max_per_day"`
	} `json:"allowed_counterparties"`
	Sources         []string          `json:"allowed_source_accounts"`
	MaxPerPayment   map[string]string `json:"max_per_payment"`
	MaxPerDay       map[string]string `json:"max_per_day"`
	MaxOpenDrafts   *int              `json:"max_open_drafts"`
	MaxScheduleDays *int              `json:"max_schedule_days"`
	ReferenceMaxLen *int              `json:"reference_max_len"`
}

// Load reads and validates the policy file. Any problem is an error; there is
// no fallback to defaults for a missing or loose file.
func Load(path string) (*Policy, error) {
	raw, err := securefile.Read(path)
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var ff fileFormat
	if err := dec.Decode(&ff); err != nil {
		return nil, fmt.Errorf("policy: invalid JSON: %w", err)
	}
	if dec.More() {
		return nil, errors.New("policy: trailing data after JSON object")
	}
	return build(&ff)
}

func build(ff *fileFormat) (*Policy, error) {
	p := &Policy{
		AllowedCounterparties: map[string]Counterparty{},
		AllowedSourceAccounts: ff.Sources,
		MaxPerPayment:         map[string]decimal.Decimal{},
		MaxPerDay:             map[string]decimal.Decimal{},
		MaxOpenDrafts:         5,
		ReferenceMaxLen:       35,
	}
	for _, c := range ff.Counterparties {
		if c.ID == "" {
			return nil, errors.New("policy: counterparty id is empty")
		}
		if _, dup := p.AllowedCounterparties[c.ID]; dup {
			return nil, fmt.Errorf("policy: duplicate counterparty id %q", c.ID)
		}
		var perDay map[string]decimal.Decimal
		if c.MaxPerDay != nil {
			if len(c.MaxPerDay) == 0 {
				return nil, errors.New("policy: counterparty max_per_day must not be empty (omit it for no extra cap)")
			}
			perDay = map[string]decimal.Decimal{}
			if err := caps(c.MaxPerDay, perDay); err != nil {
				return nil, err
			}
			for cur := range perDay {
				if _, ok := ff.MaxPerPayment[cur]; !ok {
					return nil, fmt.Errorf("policy: counterparty max_per_day currency %s has no max_per_payment", cur)
				}
			}
		}
		p.AllowedCounterparties[c.ID] = Counterparty{Label: c.Label, AccountID: c.AccountID, MaxPerDay: perDay}
	}
	if len(p.AllowedCounterparties) == 0 {
		return nil, errors.New("policy: allowed_counterparties must not be empty")
	}
	if len(p.AllowedSourceAccounts) == 0 {
		return nil, errors.New("policy: allowed_source_accounts must not be empty")
	}
	seen := map[string]bool{}
	for _, s := range p.AllowedSourceAccounts {
		if s == "" {
			return nil, errors.New("policy: source account id is empty")
		}
		if seen[s] {
			return nil, fmt.Errorf("policy: duplicate source account %q", s)
		}
		seen[s] = true
	}
	if len(ff.MaxPerPayment) == 0 {
		return nil, errors.New("policy: max_per_payment must not be empty")
	}
	if err := caps(ff.MaxPerPayment, p.MaxPerPayment); err != nil {
		return nil, err
	}
	if err := caps(ff.MaxPerDay, p.MaxPerDay); err != nil {
		return nil, err
	}
	for c := range p.MaxPerPayment {
		if _, ok := p.MaxPerDay[c]; !ok {
			return nil, fmt.Errorf("policy: currency %s has no max_per_day", c)
		}
	}
	for c := range p.MaxPerDay {
		if _, ok := p.MaxPerPayment[c]; !ok {
			return nil, fmt.Errorf("policy: currency %s has no max_per_payment", c)
		}
	}
	if err := intIn("max_open_drafts", ff.MaxOpenDrafts, 1, 50, &p.MaxOpenDrafts); err != nil {
		return nil, err
	}
	if err := intIn("max_schedule_days", ff.MaxScheduleDays, 0, 30, &p.MaxScheduleDays); err != nil {
		return nil, err
	}
	if err := intIn("reference_max_len", ff.ReferenceMaxLen, 1, 140, &p.ReferenceMaxLen); err != nil {
		return nil, err
	}
	return p, nil
}

func caps(in map[string]string, out map[string]decimal.Decimal) error {
	for cur, s := range in {
		if !currencyRE.MatchString(cur) {
			return fmt.Errorf("policy: invalid currency %q", cur)
		}
		d, err := decimal.NewFromString(s)
		if err != nil || !d.IsPositive() {
			return fmt.Errorf("policy: cap for %s must be a decimal greater than 0", cur)
		}
		out[cur] = d
	}
	return nil
}

func intIn(name string, v *int, lo, hi int, dst *int) error {
	if v == nil {
		return nil
	}
	if *v < lo || *v > hi {
		return fmt.Errorf("policy: %s must be between %d and %d", name, lo, hi)
	}
	*dst = *v
	return nil
}

// Validate checks a request against the policy. Errors never list other
// allowlist entries.
func (p *Policy) Validate(r DraftRequest, today time.Time) error {
	if _, ok := p.AllowedCounterparties[r.CounterpartyID]; !ok {
		return errors.New("counterparty is not in the policy allowlist")
	}
	okSrc := false
	for _, s := range p.AllowedSourceAccounts {
		if s == r.AccountID {
			okSrc = true
		}
	}
	if !okSrc {
		return errors.New("source account is not allowed by the policy")
	}
	maxAmt, ok := p.MaxPerPayment[r.Currency]
	if !ok {
		return fmt.Errorf("currency %q is not allowed by the policy", r.Currency)
	}
	if !r.Amount.IsPositive() {
		return errors.New("amount must be greater than 0")
	}
	if !r.Amount.Round(8).Equal(r.Amount) {
		return errors.New("amount has more than 8 decimal places")
	}
	if r.Amount.GreaterThan(maxAmt) {
		return fmt.Errorf("amount exceeds the per-payment limit of %s %s", maxAmt.String(), r.Currency)
	}
	n := utf8.RuneCountInString(r.Reference)
	if n < 1 || n > p.ReferenceMaxLen {
		return fmt.Errorf("reference must be 1 to %d characters", p.ReferenceMaxLen)
	}
	if strings.TrimSpace(r.Reference) == "" {
		return errors.New("reference must not be blank")
	}
	if !referenceRE.MatchString(r.Reference) {
		return errors.New("reference may only contain A-Z a-z 0-9 space . , / # : _ -")
	}
	if r.ScheduleFor != nil {
		if p.MaxScheduleDays == 0 {
			return errors.New("scheduling is not allowed by the policy")
		}
		d := day(*r.ScheduleFor)
		t0 := day(today)
		if d.Before(t0.AddDate(0, 0, 1)) || d.After(t0.AddDate(0, 0, p.MaxScheduleDays)) {
			return fmt.Errorf("schedule_for must be between tomorrow and %d days from today (UTC)", p.MaxScheduleDays)
		}
	}
	return nil
}

func day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (p *Policy) Limits(currency string) (maxPerDay decimal.Decimal, maxOpen int) {
	return p.MaxPerDay[currency], p.MaxOpenDrafts
}

// CounterpartyDayCap returns the extra rolling-24h cap, if the policy sets one.
// A currency missing from a counterparty's map has only the global cap.
func (p *Policy) CounterpartyDayCap(id, currency string) (decimal.Decimal, bool) {
	c, ok := p.AllowedCounterparties[id].MaxPerDay[currency]
	return c, ok
}

func (p *Policy) Label(id string) string { return p.AllowedCounterparties[id].Label }

func (p *Policy) ReceiverAccount(id string) string { return p.AllowedCounterparties[id].AccountID }
