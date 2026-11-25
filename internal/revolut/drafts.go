package revolut

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/shopspring/decimal"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func validID(id string) bool { return idPattern.MatchString(id) }

// DraftWriter is the only client that can write, and only to create and
// delete payment drafts. It never sends, approves or edits anything.
type DraftWriter struct{ *Client }

// NewDraftWriter builds the write client. It never follows redirects.
func NewDraftWriter(baseURL string, key config.Secret, hc *http.Client) *DraftWriter {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	cp := *hc
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := New(baseURL, key, &cp)
	c.writer = true
	return &DraftWriter{c}
}

type DraftPayment struct {
	AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference string
	Amount                                                            decimal.Decimal
}

type PaymentDraftRequest struct {
	Title, ScheduleFor string
	Payment            DraftPayment
}

type PaymentDraftInfo struct {
	ID, Title, ScheduledFor, Source string
	PaymentsCount                   int
}

// jsonNumber writes a decimal as an exact, unquoted JSON number.
type jsonNumber decimal.Decimal

func (n jsonNumber) MarshalJSON() ([]byte, error) { return []byte(decimal.Decimal(n).String()), nil }

type draftBody struct {
	Title       string         `json:"title"`
	ScheduleFor string         `json:"schedule_for,omitempty"`
	Payments    []draftPayment `json:"payments"`
}

type draftPayment struct {
	AccountID string        `json:"account_id"`
	Receiver  draftReceiver `json:"receiver"`
	Amount    jsonNumber    `json:"amount"`
	Currency  string        `json:"currency"`
	Reference string        `json:"reference"`
}

type draftReceiver struct {
	CounterpartyID string `json:"counterparty_id"`
	AccountID      string `json:"account_id,omitempty"`
}

// CreatePaymentDraft creates a one-payment draft. Success is exactly HTTP 201
// with a well-formed id. The POST is never retried except on HTTP 429.
func (w *DraftWriter) CreatePaymentDraft(ctx context.Context, r PaymentDraftRequest) (string, error) {
	p := r.Payment
	body := draftBody{Title: r.Title, ScheduleFor: r.ScheduleFor, Payments: []draftPayment{{
		AccountID: p.AccountID, Receiver: draftReceiver{p.CounterpartyID, p.ReceiverAccountID},
		Amount: jsonNumber(p.Amount), Currency: p.Currency, Reference: p.Reference,
	}}}
	var out struct {
		ID json.RawMessage `json:"id"`
	}
	status, err := w.do(ctx, http.MethodPost, "/payment-drafts", nil, body, &out)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", fmt.Errorf("revolut: create draft: unexpected HTTP %d", status)
	}
	// The spec types the id as string or number.
	// Only a JSON string or number is accepted; null, bool, object and array are not ids.
	var id string
	if raw := bytes.TrimSpace(out.ID); len(raw) > 0 {
		switch {
		case raw[0] == '"':
			if json.Unmarshal(raw, &id) != nil {
				id = ""
			}
		case raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9'):
			id = string(raw)
		}
	}
	if !validID(id) {
		return "", errors.New("revolut: create draft: response id missing or malformed")
	}
	return id, nil
}

func (w *DraftWriter) DeletePaymentDraft(ctx context.Context, id string) error {
	if !validID(id) {
		return errors.New("revolut: invalid draft id")
	}
	_, err := w.do(ctx, http.MethodDelete, "/payment-drafts/"+url.PathEscape(id), nil, nil, nil)
	return err
}

type orderInfo struct {
	ID            string `json:"id"`
	ScheduledFor  string `json:"scheduled_for"`
	Title         string `json:"title"`
	PaymentsCount int    `json:"payments_count"`
	Source        string `json:"source"`
}

func (w *DraftWriter) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftInfo, error) {
	var out struct {
		Orders []orderInfo `json:"payment_orders"`
	}
	if err := w.get(ctx, "/payment-drafts", url.Values{"source": {"api"}}, &out); err != nil {
		return nil, err
	}
	res := make([]PaymentDraftInfo, 0, len(out.Orders))
	for _, o := range out.Orders {
		res = append(res, PaymentDraftInfo{o.ID, o.Title, o.ScheduledFor, o.Source, o.PaymentsCount})
	}
	return res, nil
}

func (w *DraftWriter) GetPaymentDraft(ctx context.Context, id string) (PaymentDraftInfo, bool, error) {
	if !validID(id) {
		return PaymentDraftInfo{}, false, errors.New("revolut: invalid draft id")
	}
	var out struct {
		ScheduledFor string            `json:"scheduled_for"`
		Title        string            `json:"title"`
		Source       string            `json:"source"`
		Payments     []json.RawMessage `json:"payments"`
	}
	if err := w.get(ctx, "/payment-drafts/"+url.PathEscape(id), nil, &out); err != nil {
		if IsNotFound(err) {
			return PaymentDraftInfo{}, false, nil
		}
		return PaymentDraftInfo{}, false, err
	}
	return PaymentDraftInfo{id, out.Title, out.ScheduledFor, out.Source, len(out.Payments)}, true, nil
}

// DraftOutcomeOf reports whether a failed create definitely did not create a
// draft. Timeouts, transport errors, 408, 409 and 5xx leave the outcome unknown.
func DraftOutcomeOf(err error) (definiteFailure bool) {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	return e.Status >= 400 && e.Status < 500 && e.Status != http.StatusRequestTimeout && e.Status != http.StatusConflict
}
