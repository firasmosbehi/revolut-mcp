package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

const validJSON = `{"allowed_counterparties":[{"id":"cp-1","label":"Landlord","account_id":"racc-1"},{"id":"cp-2","label":"Free"}],
"allowed_source_accounts":["src-1"],"max_per_payment":{"EUR":"500"},"max_per_day":{"EUR":"1000"}}`

func write(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func load(t *testing.T, body string) *Policy {
	t.Helper()
	p, err := Load(write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func req() DraftRequest {
	return DraftRequest{AccountID: "src-1", CounterpartyID: "cp-1", Currency: "EUR", Reference: "Rent Nov", Amount: decimal.RequireFromString("10")}
}

var today = time.Date(2026, 11, 25, 15, 0, 0, 0, time.UTC)

func TestLoadValid(t *testing.T) {
	p := load(t, validJSON)
	if len(p.AllowedCounterparties) != 2 || p.Label("cp-1") != "Landlord" {
		t.Fatal("counterparties")
	}
	d, o := p.Limits("EUR")
	if !d.Equal(decimal.NewFromInt(1000)) || o != 5 {
		t.Fatal(d, o)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	body := strings.Replace(validJSON, `"max_per_day"`, `"bogus":1,"max_per_day"`, 1)
	if _, err := Load(write(t, body)); err == nil {
		t.Fatal("want error")
	}
}

func TestLoadRejectsLooseMode(t *testing.T) {
	p := write(t, validJSON)
	os.Chmod(p, 0o644)
	if _, err := Load(p); err == nil {
		t.Fatal("want error")
	}
}

func TestLoadRejectsSymlinkOtherOwnerLooseParent(t *testing.T) {
	p := write(t, validJSON)
	link := filepath.Join(filepath.Dir(p), "link.json")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(link); err == nil {
		t.Fatal("symlink accepted")
	}
	p2 := write(t, validJSON)
	os.Chmod(filepath.Dir(p2), 0o770)
	if _, err := Load(p2); err == nil {
		t.Fatal("group-writable parent accepted")
	}
	if os.Getuid() != 0 {
		t.Skip("other-owner case needs root")
	}
	p3 := write(t, validJSON)
	os.Chown(p3, 12345, -1)
	if _, err := Load(p3); err == nil {
		t.Fatal("other owner accepted")
	}
}

func TestLoadRejectsMissingDayCap(t *testing.T) {
	for _, b := range []string{
		`"max_per_payment":{"EUR":"500"},"max_per_day":{"USD":"5"}`,
		`"max_per_payment":{"EUR":"500"}`,
		`"max_per_payment":{"EUR":"0"},"max_per_day":{"EUR":"5"}`,
		`"max_per_payment":{"eur":"5"},"max_per_day":{"eur":"5"}`,
	} {
		body := `{"allowed_counterparties":[{"id":"cp-1","label":"L"}],"allowed_source_accounts":["s"],` + b + `}`
		if _, err := Load(write(t, body)); err == nil {
			t.Fatalf("accepted %s", b)
		}
	}
}

func TestLoadRejectsEmptyAllowlistOrSources(t *testing.T) {
	caps := `"max_per_payment":{"EUR":"5"},"max_per_day":{"EUR":"5"}`
	for _, b := range []string{
		`{"allowed_counterparties":[],"allowed_source_accounts":["s"],` + caps + `}`,
		`{"allowed_counterparties":[{"id":"c","label":"L"}],"allowed_source_accounts":[],` + caps + `}`,
	} {
		if _, err := Load(write(t, b)); err == nil {
			t.Fatal("accepted empty")
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	p := load(t, validJSON)
	if p.MaxScheduleDays != 0 || p.ReferenceMaxLen != 35 || p.MaxOpenDrafts != 5 {
		t.Fatalf("%+v", p)
	}
	p = load(t, strings.Replace(validJSON, `"max_per_day"`, `"max_schedule_days":0,"max_per_day"`, 1))
	if p.MaxScheduleDays != 0 {
		t.Fatal("explicit 0")
	}
	if _, err := Load(write(t, strings.Replace(validJSON, `"max_per_day"`, `"max_schedule_days":31,"max_per_day"`, 1))); err == nil {
		t.Fatal("31 accepted")
	}
}

func TestValidateAllowlist(t *testing.T) {
	p := load(t, validJSON)
	r := req()
	r.CounterpartyID = "cp-evil"
	err := p.Validate(r, today)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "cp-1") || strings.Contains(err.Error(), "Landlord") {
		t.Fatal("leaks allowlist")
	}
}

func TestValidateSourceAccount(t *testing.T) {
	p := load(t, validJSON)
	r := req()
	r.AccountID = "other"
	if p.Validate(r, today) == nil {
		t.Fatal("want error")
	}
}

func TestValidateAmountBoundaries(t *testing.T) {
	p := load(t, validJSON)
	for amt, ok := range map[string]bool{"0": false, "-1": false, "500": true, "500.01": false, "0.00000001": true, "0.000000001": false, "1.10": true} {
		r := req()
		r.Amount = decimal.RequireFromString(amt)
		if got := p.Validate(r, today) == nil; got != ok {
			t.Fatalf("%s: got ok=%v", amt, got)
		}
	}
}

func TestValidateCurrencyNotCapped(t *testing.T) {
	p := load(t, validJSON)
	r := req()
	r.Currency = "USD"
	if p.Validate(r, today) == nil {
		t.Fatal("want error")
	}
}

func TestValidateReference(t *testing.T) {
	p := load(t, validJSON)
	bad := []string{"", strings.Repeat("a", 36), "a\nb", "a\x1b[31m", "a‮b", "a​b", "аbc", "é"}
	for _, ref := range bad {
		r := req()
		r.Reference = ref
		if p.Validate(r, today) == nil {
			t.Fatalf("accepted %q", ref)
		}
	}
	r := req()
	r.Reference = strings.Repeat("a", 35)
	if err := p.Validate(r, today); err != nil {
		t.Fatal(err)
	}
	p2 := load(t, strings.Replace(validJSON, `"max_per_day"`, `"reference_max_len":140,"max_per_day"`, 1))
	r.Reference = strings.Repeat("a", 140)
	if err := p2.Validate(r, today); err != nil {
		t.Fatal(err)
	}
	r.Reference = strings.Repeat("a", 141)
	if p2.Validate(r, today) == nil {
		t.Fatal("141 accepted")
	}
}

func TestValidateSchedule(t *testing.T) {
	r := req()
	at := func(days int) *time.Time {
		d := today.AddDate(0, 0, days).Add(3 * time.Hour)
		return &d
	}
	p := load(t, validJSON)
	r.ScheduleFor = at(1)
	if p.Validate(r, today) == nil {
		t.Fatal("default must reject schedule")
	}
	p = load(t, strings.Replace(validJSON, `"max_per_day"`, `"max_schedule_days":7,"max_per_day"`, 1))
	for d, ok := range map[int]bool{0: false, 1: true, 7: true, 8: false} {
		r.ScheduleFor = at(d)
		if got := p.Validate(r, today) == nil; got != ok {
			t.Fatalf("day %d: ok=%v", d, got)
		}
	}
}

func TestReceiverAccountPinned(t *testing.T) {
	p := load(t, validJSON)
	if p.ReceiverAccount("cp-1") != "racc-1" || p.ReceiverAccount("cp-2") != "" || p.ReceiverAccount("zz") != "" {
		t.Fatal("receiver account")
	}
}

func TestLoadRejectsDuplicates(t *testing.T) {
	caps := `"max_per_payment":{"EUR":"5"},"max_per_day":{"EUR":"5"}`
	for _, b := range []string{
		`{"allowed_counterparties":[{"id":"c","label":"A","account_id":"x"},{"id":"c","label":"B","account_id":"y"}],"allowed_source_accounts":["s"],` + caps + `}`,
		`{"allowed_counterparties":[{"id":"c","label":"A"}],"allowed_source_accounts":["s","s"],` + caps + `}`,
	} {
		if _, err := Load(write(t, b)); err == nil {
			t.Fatal("accepted duplicate")
		}
	}
}
