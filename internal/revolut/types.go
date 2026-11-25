// Package revolut is a small read-only client for the Revolut Business API.
package revolut

import (
	"time"

	"github.com/shopspring/decimal"
)

type Account struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Currency  string          `json:"currency"`
	State     string          `json:"state"`
	Balance   decimal.Decimal `json:"balance"`
	Public    bool            `json:"public"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type Transaction struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	State       string     `json:"state"`
	RequestID   string     `json:"request_id"`
	Reference   string     `json:"reference"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at"`
	Merchant    *Merchant  `json:"merchant"`
	Legs        []Leg      `json:"legs"`
	Card        *Card      `json:"card"`
}

type Leg struct {
	LegID        string           `json:"leg_id"`
	AccountID    string           `json:"account_id"`
	Currency     string           `json:"currency"`
	Description  string           `json:"description"`
	Amount       decimal.Decimal  `json:"amount"`
	Fee          *decimal.Decimal `json:"fee"`
	Balance      *decimal.Decimal `json:"balance"`
	Counterparty *LegCounterparty `json:"counterparty"`
}

// LegCounterparty is the spec's TransactionCounterparty.
type LegCounterparty struct {
	ID          string `json:"id"`
	AccountID   string `json:"account_id"`
	AccountType string `json:"account_type"`
}

type Merchant struct {
	Name         string `json:"name"`
	City         string `json:"city"`
	CategoryCode string `json:"category_code"`
	Country      string `json:"country"`
}

type Card struct {
	CardNumber string `json:"card_number"`
}

type Counterparty struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	State       string                `json:"state"`
	ProfileType string                `json:"profile_type"`
	Country     string                `json:"country"`
	CreatedAt   time.Time             `json:"created_at"`
	UpdatedAt   time.Time             `json:"updated_at"`
	Accounts    []CounterpartyAccount `json:"accounts"`
}

type CounterpartyAccount struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Currency         string `json:"currency"`
	Type             string `json:"type"`
	AccountNo        string `json:"account_no"`
	IBAN             string `json:"iban"`
	BIC              string `json:"bic"`
	SortCode         string `json:"sort_code"`
	BankCountry      string `json:"bank_country"`
	RecipientCharges string `json:"recipient_charges"`
}

// Money is the spec's AmountWithCurrency / Fee.
type Money struct {
	Amount   decimal.Decimal `json:"amount"`
	Currency string          `json:"currency"`
}

// Rate is the spec's ExchangeRateResponse.
type Rate struct {
	From     Money           `json:"from"`
	To       Money           `json:"to"`
	Rate     decimal.Decimal `json:"rate"`
	Fee      Money           `json:"fee"`
	RateDate time.Time       `json:"rate_date"`
}

// TxQuery filters GET /transactions. Zero values are omitted.
type TxQuery struct {
	From, To time.Time
	Account  string
	Count    int
	Type     string
}
