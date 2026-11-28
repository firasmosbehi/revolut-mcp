package revolut

import (
	"bytes"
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
	maxAttempts = 5
	maxBackoff  = 10 * time.Second
)

type Client struct {
	base   string
	key    config.Secret
	hc     *http.Client
	writer bool    // set only by NewDraftWriter
	signer *Signer // nil unless the API key has request signing enabled
}

// New builds a client. A nil hc gets a 30 s timeout. Redirects are never
// followed, so credentials and signatures only go to the configured host.
func New(baseURL string, key config.Secret, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	cp := *hc
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: strings.TrimRight(baseURL, "/"), key: key, hc: &cp}
}

// Format keeps every fmt verb from printing the client's fields: fmt does not
// call Secret's methods on unexported fields, so %+v would show the API key.
func (c Client) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "revolut.Client") }

type APIError struct {
	Status           int
	ErrorID, Message string
	keyEnv           string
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
		env := e.keyEnv
		if env == "" {
			env = "REVOLUT_API_KEY"
		}
		s += " (check " + env + " and the key's permissions)"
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
	_, err := c.do(ctx, http.MethodGet, path, q, nil, out)
	return err
}

// do is the only function that performs HTTP. Writes are refused before any
// I/O unless this is a draft writer and the call is on its tiny allowlist.
// It returns the final HTTP status; out == nil or a 204 skips body decoding.
func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any) (int, error) {
	if err := c.checkWrite(method, path); err != nil {
		return 0, err
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return 0, fmt.Errorf("revolut: encode request: %w", err)
		}
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	for attempt := 1; ; attempt++ {
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return 0, fmt.Errorf("revolut: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.key.Reveal())
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "revolut-mcp")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.signer != nil { // inside the loop: each attempt gets a fresh timestamp
			c.signer.apply(req, payload, time.Now())
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return 0, fmt.Errorf("revolut: %s %s: %w", method, path, err)
		}
		rb, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if rerr != nil {
			return resp.StatusCode, fmt.Errorf("revolut: read response: %w", rerr)
		}
		if resp.StatusCode/100 == 2 {
			if out != nil && resp.StatusCode != http.StatusNoContent {
				if err := json.Unmarshal(rb, out); err != nil {
					return resp.StatusCode, fmt.Errorf("revolut: decode %s: %w", path, err)
				}
			}
			return resp.StatusCode, nil
		}
		ae := &APIError{Status: resp.StatusCode, keyEnv: c.keyEnv()}
		var eb struct {
			ErrorID string `json:"error_id"`
			Message string `json:"message"`
		}
		if json.Unmarshal(rb, &eb) == nil {
			ae.ErrorID, ae.Message = redact.CleanText(eb.ErrorID), redact.CleanText(eb.Message)
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests
		if method != http.MethodPost && resp.StatusCode == http.StatusServiceUnavailable {
			// A POST may have been applied before a 5xx, and has no idempotency key.
			retryable = true
		}
		if !retryable || attempt >= maxAttempts {
			return resp.StatusCode, ae
		}
		t := time.NewTimer(retryWait(attempt, resp.Header.Get("Retry-After")))
		select {
		case <-ctx.Done():
			t.Stop()
			return 0, fmt.Errorf("revolut: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// retryWait honours Retry-After (in seconds), else doubles from one second.
// Both are capped at maxBackoff.
func retryWait(attempt int, retryAfter string) time.Duration {
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		return min(time.Duration(s)*time.Second, maxBackoff)
	}
	return min(time.Second<<min(attempt-1, 10), maxBackoff)
}

func (c *Client) keyEnv() string {
	if c.writer {
		return "REVOLUT_WRITE_API_KEY"
	}
	return "REVOLUT_API_KEY"
}

// checkWrite is the single choke point for non-read requests.
func (c *Client) checkWrite(method, path string) error {
	if method == http.MethodGet || method == http.MethodHead {
		return nil
	}
	if !c.writer {
		return fmt.Errorf("revolut: %s %s refused: read-only client", method, path)
	}
	if method == http.MethodPost && path == "/payment-drafts" {
		return nil
	}
	if id, ok := strings.CutPrefix(path, "/payment-drafts/"); ok && method == http.MethodDelete && validID(id) {
		return nil
	}
	return fmt.Errorf("revolut: %s %s refused: not an allowed draft operation", method, path)
}
