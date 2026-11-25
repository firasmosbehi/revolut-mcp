package service

import (
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/redact"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
)

// Views are the MCP tool output shapes. Money is a decimal string.

type AccountView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	Balance  string `json:"balance"`
	State    string `json:"state"`
}

type TxView struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	State        string `json:"state"`
	CreatedAt    string `json:"created_at"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	Fee          string `json:"fee,omitempty"`
	Merchant     string `json:"merchant"`
	Reference    string `json:"reference"`
	Counterparty string `json:"counterparty"`
	Card         string `json:"card"`
}

type CounterpartyAccountView struct {
	Currency  string `json:"currency"`
	Type      string `json:"type"`
	AccountNo string `json:"account_no"`
	IBAN      string `json:"iban"`
	BIC       string `json:"bic"`
	SortCode  string `json:"sort_code"`
}

type CounterpartyView struct {
	ID       string                    `json:"id"`
	Name     string                    `json:"name"`
	State    string                    `json:"state"`
	Country  string                    `json:"country"`
	Accounts []CounterpartyAccountView `json:"accounts"`
}

type RateView struct {
	FromAmount   string `json:"from_amount"`
	FromCurrency string `json:"from_currency"`
	ToAmount     string `json:"to_amount"`
	ToCurrency   string `json:"to_currency"`
	Rate         string `json:"rate"`
	FeeAmount    string `json:"fee_amount"`
	FeeCurrency  string `json:"fee_currency"`
	RateDate     string `json:"rate_date"`
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func accountView(a revolut.Account) AccountView {
	return AccountView{ID: a.ID, Name: redact.CleanText(a.Name), Currency: a.Currency, Balance: a.Balance.String(), State: a.State}
}

// pickLeg returns the leg of the queried account, else the first leg, else nil.
func pickLeg(t revolut.Transaction, account string) *revolut.Leg {
	if account != "" {
		for i := range t.Legs {
			if t.Legs[i].AccountID == account {
				return &t.Legs[i]
			}
		}
	}
	if len(t.Legs) == 0 {
		return nil
	}
	return &t.Legs[0]
}

func txView(t revolut.Transaction, account string) TxView {
	v := TxView{
		ID: t.ID, Type: t.Type, State: t.State, CreatedAt: ts(t.CreatedAt),
		Reference: redact.CleanText(t.Reference),
	}
	if t.Merchant != nil {
		v.Merchant = redact.CleanText(t.Merchant.Name)
	}
	if t.Card != nil {
		v.Card = redact.MaskCard(t.Card.CardNumber)
	}
	if l := pickLeg(t, account); l != nil {
		v.Amount, v.Currency = l.Amount.String(), l.Currency
		if l.Fee != nil {
			v.Fee = l.Fee.String()
		}
		v.Counterparty = redact.CleanText(l.Description)
	}
	return v
}

func counterpartyView(c revolut.Counterparty) CounterpartyView {
	v := CounterpartyView{ID: c.ID, Name: redact.CleanText(c.Name), State: redact.CleanText(c.State), Country: redact.CleanText(c.Country), Accounts: []CounterpartyAccountView{}}
	for _, a := range c.Accounts {
		av := CounterpartyAccountView{Currency: a.Currency, Type: a.Type, BIC: redact.CleanText(a.BIC), SortCode: redact.CleanText(a.SortCode)}
		if a.AccountNo != "" {
			av.AccountNo = redact.MaskIBAN(a.AccountNo)
		}
		if a.IBAN != "" {
			av.IBAN = redact.MaskIBAN(a.IBAN)
		}
		v.Accounts = append(v.Accounts, av)
	}
	return v
}
