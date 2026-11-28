package revolut

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func newTest(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL, "k", srv.Client())
}

func TestSendsBearerAndPath(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.URL.Path != "/accounts" {
			t.Errorf("got %q %q", r.Header.Get("Authorization"), r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("User-Agent") != "revolut-mcp" {
			t.Errorf("bad headers %v", r.Header)
		}
		w.Write([]byte(`[{"id":"a1","name":"Main","currency":"EUR","balance":10.5}]`))
	})
	got, err := c.ListAccounts(context.Background())
	if err != nil || len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestListTransactionsQuery(t *testing.T) {
	var q url.Values
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query()
		w.Write([]byte(`[]`))
	})
	from := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	_, err := c.ListTransactions(context.Background(), TxQuery{From: from, To: from.Add(time.Hour), Account: "a b", Count: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("from") != "2026-01-02T02:04:05Z" || q.Get("to") != "2026-01-02T03:04:05Z" ||
		q.Get("count") != "1000" || q.Get("account") != "a b" {
		t.Errorf("query %v", q)
	}
	if _, ok := q["type"]; ok {
		t.Errorf("type should be omitted: %v", q)
	}
	_, _ = c.ListTransactions(context.Background(), TxQuery{})
	if len(q) != 0 {
		t.Errorf("empty query expected, got %v", q)
	}
}

func TestDecodeAmountsExact(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"t","legs":[{"leg_id":"l","amount":-0.1,"balance":1234.567,"currency":"EUR"}]}`))
	})
	tx, err := c.GetTransaction(context.Background(), "t")
	if err != nil {
		t.Fatal(err)
	}
	l := tx.Legs[0]
	if !l.Amount.Equal(decimal.RequireFromString("-0.1")) || l.Balance == nil || l.Balance.String() != "1234.567" {
		t.Errorf("%v %v", l.Amount, l.Balance)
	}
}

func TestGetRateAmount(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/rate" || q.Get("from") != "EUR" || q.Get("to") != "USD" || q.Get("amount") != "100.1" {
			t.Errorf("%v", r.URL)
		}
		w.Write([]byte(`{"from":{"amount":100.10,"currency":"EUR"},"to":{"amount":110.11,"currency":"USD"},"rate":1.1001,"fee":{"amount":0,"currency":"EUR"},"rate_date":"2026-01-01T00:00:00Z"}`))
	})
	a := decimal.RequireFromString("100.10")
	r, err := c.GetRate(context.Background(), "EUR", "USD", &a)
	if err != nil || r.Rate.String() != "1.1001" || r.To.Amount.String() != "110.11" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRetriesOn429(t *testing.T) {
	var n int32
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`[]`))
	})
	if _, err := c.ListAccounts(context.Background()); err != nil || n != 2 {
		t.Fatalf("err=%v n=%d", err, n)
	}

	n = 0
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(429)
	})
	if _, err := c.ListAccounts(context.Background()); err == nil || n != maxAttempts {
		t.Fatalf("err=%v n=%d", err, n)
	}
}

func TestNoRetryOn400(t *testing.T) {
	var n int32
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(400)
	})
	if _, err := c.ListAccounts(context.Background()); err == nil || n != 1 {
		t.Fatalf("err=%v n=%d", err, n)
	}
}

func TestUnauthorizedErrorHidesKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error_id":"abc","message":"bad"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "SECRETKEY", srv.Client())
	_, err := c.ListAccounts(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	s := err.Error()
	if !strings.Contains(s, "abc") || !strings.Contains(s, "REVOLUT_API_KEY") || strings.Contains(s, "SECRETKEY") {
		t.Errorf("error text %q", s)
	}
}

func TestNotFound(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	_, err := c.GetTransaction(context.Background(), "x")
	if !IsNotFound(err) {
		t.Fatalf("got %v", err)
	}
}

func TestCtxCancelDuringBackoff(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(503)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.ListAccounts(ctx); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
}

func TestServerErrorTextCleaned(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error_id":"e\u001b[2J1","message":"bad\u001b[2J\n` + strings.Repeat("x", 1000) + `"}`))
	})
	_, err := c.ListAccounts(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatal(err)
	}
	if strings.ContainsAny(err.Error(), "\x1b\n") || len([]rune(ae.Message)) > 201 {
		t.Errorf("not cleaned: %q", err.Error())
	}
}

// Revolut sends no Retry-After with its 429s (seen on the sandbox), and
// one-second retries were not enough, so the wait doubles each time.
func TestRetryWaitBacksOffWithoutRetryAfter(t *testing.T) {
	for attempt, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 4: 8 * time.Second, 9: maxBackoff} {
		if got := retryWait(attempt, ""); got != want {
			t.Errorf("attempt %d: %v, want %v", attempt, got, want)
		}
	}
	if retryWait(3, "0") != 0 || retryWait(1, "600") != maxBackoff || retryWait(2, "soon") != 2*time.Second {
		t.Error("Retry-After handling")
	}
}
