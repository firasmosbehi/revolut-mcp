package revolut

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/redact"
	"github.com/shopspring/decimal"
)

const (
	maxAttempts = 3
	maxBackoff  = 10 * time.Second
)

type Client struct {
	base string
	key  config.Secret
	hc   *http.Client
}

// New builds a client. A nil hc gets a 30 s timeout.
func New(baseURL string, key config.Secret, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), key: key, hc: hc}
}

type APIError struct {
	Status           int
	ErrorID, Message string
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("revolut: HTTP %d", e.Status)
	if e.ErrorID != "" {
		s += " error_id=" + e.ErrorID
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		s += " (check REVOLUT_API_KEY and the key's permissions)"
	}
	return s
}

func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (c *Client) ListAccounts(ctx context.Context) ([]Account, error) {
	var out []Account
	err := c.get(ctx, "/accounts", nil, &out)
	return out, err
}

func (c *Client) ListTransactions(ctx context.Context, q TxQuery) ([]Transaction, error) {
	v := url.Values{}
	if !q.From.IsZero() {
		v.Set("from", q.From.UTC().Format(time.RFC3339))
	}
	if !q.To.IsZero() {
		v.Set("to", q.To.UTC().Format(time.RFC3339))
	}
	if q.Account != "" {
		v.Set("account", q.Account)
	}
	if q.Count != 0 {
		v.Set("count", strconv.Itoa(q.Count))
	}
	if q.Type != "" {
		v.Set("type", q.Type)
	}
	var out []Transaction
	err := c.get(ctx, "/transactions", v, &out)
	return out, err
}

func (c *Client) GetTransaction(ctx context.Context, id string) (Transaction, error) {
	var out Transaction
	err := c.get(ctx, "/transaction/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) ListCounterparties(ctx context.Context) ([]Counterparty, error) {
	var out []Counterparty
	err := c.get(ctx, "/counterparties", nil, &out)
	return out, err
}

func (c *Client) GetRate(ctx context.Context, from, to string, amount *decimal.Decimal) (Rate, error) {
	v := url.Values{"from": {from}, "to": {to}}
	if amount != nil {
		v.Set("amount", amount.String())
	}
	var out Rate
	err := c.get(ctx, "/rate", v, &out)
	return out, err
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return fmt.Errorf("revolut: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.key.Reveal())
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "revolut-mcp")
		resp, err := c.hc.Do(req)
		if err != nil {
			return fmt.Errorf("revolut: GET %s: %w", path, err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if rerr != nil {
			return fmt.Errorf("revolut: read response: %w", rerr)
		}
		if resp.StatusCode/100 == 2 {
			if err := json.Unmarshal(body, out); err != nil {
				return fmt.Errorf("revolut: decode %s: %w", path, err)
			}
			return nil
		}
		ae := &APIError{Status: resp.StatusCode}
		var eb struct {
			ErrorID string `json:"error_id"`
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &eb) == nil {
			ae.ErrorID, ae.Message = redact.CleanText(eb.ErrorID), redact.CleanText(eb.Message)
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if !retryable || attempt >= maxAttempts {
			return ae
		}
		wait := time.Second
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
			wait = min(time.Duration(s)*time.Second, maxBackoff)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("revolut: %w", ctx.Err())
		case <-t.C:
		}
	}
}
