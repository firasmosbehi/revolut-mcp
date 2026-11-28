package statement

import (
	"strings"
	"testing"
)

const header = "Date started (UTC),Date completed (UTC),ID,Type,Description,Reference,Card number,Payment currency,Amount,Fee,Account,Beneficiary IBAN\n"

func parse(s string) (int, error) {
	txs, err := Parse(strings.NewReader(s))
	return len(txs), err
}

func TestParseMapsColumns(t *testing.T) {
	in := "\ufeff" + header +
		"2026-04-22 09:14:00,2026-04-22 09:14:13,a1,CARD_PAYMENT,Acme Coffee,,516794******1234,GBP,-3.50,0.00,GBP Main,\n" +
		"2026-04-23,,a2,TRANSFER,To Bob DE89370400440532013000,\x1b[31mrent DE89370400440532013000,,EUR,-100,0.20,EUR Main,DE89370400440532013000\n"
	txs, err := Parse(strings.NewReader(in))
	if err != nil || len(txs) != 2 {
		t.Fatal(len(txs), err)
	}
	a, b := txs[0], txs[1]
	if a.ID != "a1" || a.AccountID != "csv:GBP Main" || a.Type != "card_payment" || a.State != "completed" ||
		a.Amount.String() != "-3.5" || a.Currency != "GBP" || a.Merchant != "Acme Coffee" || a.Counterparty != "" ||
		a.CreatedAt.Format("2006-01-02T15:04:05Z") != "2026-04-22T09:14:00Z" {
		t.Fatalf("%+v", a)
	}
	// No completion date means pending; non-card text is a counterparty.
	if b.State != "pending" || b.Merchant != "" || b.Fee.String() != "0.2" {
		t.Fatalf("%+v", b)
	}
	for _, s := range []string{b.Counterparty, b.Reference} {
		if strings.Contains(s, "370400440532") || strings.ContainsRune(s, '\x1b') {
			t.Errorf("not cleaned: %q", s)
		}
	}
}

func TestStateColumnWins(t *testing.T) {
	txs, err := Parse(strings.NewReader("Date started (UTC),ID,Type,Description,Payment currency,Amount,State\n2026-01-02,x,FEE,f,GBP,-1,DECLINED\n"))
	if err != nil || txs[0].State != "declined" || txs[0].AccountID != "csv:GBP" {
		t.Fatal(txs, err)
	}
}

func TestParseRejects(t *testing.T) {
	row := "2026-04-22,2026-04-22,a1,CARD_PAYMENT,X,,,GBP,-3.50,0,Main,\n"
	for name, in := range map[string]string{
		"empty":                 "",
		"header only":           header,
		"personal export":       "Type,Product,Started Date,Completed Date,Description,Amount,Currency,State,Balance\n",
		"bad amount":            header + strings.Replace(row, "-3.50", `"1,000.00"`, 1),
		"bad date":              header + strings.Replace(row, "2026-04-22,", "22/04/2026,", 1),
		"missing id":            header + strings.Replace(row, ",a1,", ",,", 1),
		"bad currency":          header + strings.Replace(row, "GBP", "pounds", 1),
		"no completion info":    "Date started (UTC),ID,Type,Description,Payment currency,Amount\n2026-01-02,x,FEE,f,GBP,-1\n",
		"conflicting duplicate": header + row + strings.Replace(row, "-3.50", "-4", 1),
		"duplicate column":      "ID," + header,
		"short row":             header + "2026-04-22,a\n",
	} {
		if n, err := parse(in); err == nil {
			t.Errorf("%s: accepted %d rows", name, n)
		}
	}
	// An identical repeated row is harmless.
	if n, err := parse(header + row + row); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestErrorsNeverEchoCellValues(t *testing.T) {
	_, err := parse(header + "2026-04-22,,a1,X,d,,,GBP,DE89370400440532013000,0,Main,\n")
	if err == nil || strings.Contains(err.Error(), "3704") {
		t.Fatal(err)
	}
}
