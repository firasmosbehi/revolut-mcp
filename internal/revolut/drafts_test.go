package revolut

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shopspring/decimal"
)

func newWriter(t *testing.T, h http.HandlerFunc) (*DraftWriter, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewDraftWriter(srv.URL, "wkey-secret", srv.Client()), &n
}

func TestWriteAllowlistRefusesMoneyEndpoints(t *testing.T) {
	w, n := newWriter(t, func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(204) })
	cases := []struct{ m, p string }{
		{"POST", "/pay"}, {"POST", "/transfer"}, {"POST", "/exchange"},
		{"POST", "/payment-drafts/abc/payments"}, {"POST", "/payment-drafts/abc"},
		{"PATCH", "/payment-drafts/abc"}, {"PATCH", "/payment-drafts/abc/payments/def"},
		{"DELETE", "/payment-drafts/abc/payments/def"}, {"PUT", "/payment-drafts"},
		{"PUT", "/payment-drafts/abc"}, {"DELETE", "/payment-drafts"},
		{"DELETE", "/payment-drafts/../pay"}, {"DELETE", "/payment-drafts/" + strings.Repeat("a", 65)},
		{"DELETE", "/payment-drafts/"}, {"POST", "/payment-drafts/"}, {"POST", "/payment-drafts?x=1"},
	}
	for _, c := range cases {
		if _, err := w.do(context.Background(), c.m, c.p, nil, nil, nil); err == nil {
			t.Errorf("%s %s allowed", c.m, c.p)
		}
	}
	if n.Load() != 0 {
		t.Fatalf("%d requests made", n.Load())
	}
}

func TestReadClientRefusesWrites(t *testing.T) {
	var n atomic.Int32
	c := newTest(t, func(http.ResponseWriter, *http.Request) { n.Add(1) })
	for _, x := range [][2]string{{"POST", "/payment-drafts"}, {"DELETE", "/payment-drafts/abc"}, {"POST", "/pay"}} {
		if _, err := c.do(context.Background(), x[0], x[1], nil, nil, nil); err == nil {
			t.Errorf("%v allowed", x)
		}
	}
	if n.Load() != 0 {
		t.Fatal("request made")
	}
}

func TestWriteClientDoesNotFollowRedirect(t *testing.T) {
	w, n := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "/pay", http.StatusTemporaryRedirect)
	})
	_, err := w.CreatePaymentDraft(context.Background(), sampleReq("1"))
	if err == nil || n.Load() != 1 {
		t.Fatalf("err=%v requests=%d", err, n.Load())
	}
}

func sampleReq(amt string) PaymentDraftRequest {
	return PaymentDraftRequest{Title: "revolut-mcp 0123456789abcdef", Payment: DraftPayment{
		AccountID: "acc", CounterpartyID: "cp", Currency: "EUR", Reference: "inv 1", Amount: decimal.RequireFromString(amt)}}
}

func TestCreateDraftBodyAmountExact(t *testing.T) {
	var body string
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if r.Method != "POST" || r.URL.Path != "/payment-drafts" || r.Header.Get("Authorization") != "Bearer wkey-secret" {
			t.Errorf("bad request %s %s", r.Method, r.URL.Path)
		}
		rw.WriteHeader(201)
		rw.Write([]byte(`{"id":"d-1"}`))
	})
	id, err := w.CreatePaymentDraft(context.Background(), sampleReq("10.5"))
	if err != nil || id != "d-1" {
		t.Fatal(id, err)
	}
	want := `{"title":"revolut-mcp 0123456789abcdef","payments":[{"account_id":"acc","receiver":{"counterparty_id":"cp"},"amount":10.5,"currency":"EUR","reference":"inv 1"}]}`
	if body != want {
		t.Fatalf("body %s", body)
	}
	if _, err := w.CreatePaymentDraft(context.Background(), sampleReq("0.001")); err != nil || !strings.Contains(body, `"amount":0.001,`) {
		t.Fatalf("%v %s", err, body)
	}
	r := sampleReq("1")
	r.Payment.ReceiverAccountID, r.ScheduleFor = "racc", "2030-01-02"
	if _, err := w.CreatePaymentDraft(context.Background(), r); err != nil ||
		!strings.Contains(body, `"receiver":{"counterparty_id":"cp","account_id":"racc"}`) || !strings.Contains(body, `"schedule_for":"2030-01-02"`) {
		t.Fatalf("%v %s", err, body)
	}
}

func TestCreateDraftRequires201AndID(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"204":     func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(204) },
		"emptyid": func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":""}`)) },
		"badid": func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(201)
			rw.Write([]byte(`{"id":"a/../b"}`))
		},
		"null":  func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":null}`)) },
		"true":  func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":true}`)) },
		"false": func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":false}`)) },
		"obj":   func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":{}}`)) },
		"arr":   func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":[]}`)) },
		"200":   func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte(`{"id":"x"}`)) },
		"noid":  func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{}`)) },
	} {
		w, _ := newWriter(t, h)
		if id, err := w.CreatePaymentDraft(context.Background(), sampleReq("1")); err == nil {
			t.Errorf("%s: accepted id %q", name, id)
		}
	}
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(201); rw.Write([]byte(`{"id":12345}`)) })
	if id, err := w.CreatePaymentDraft(context.Background(), sampleReq("1")); err != nil || id != "12345" {
		t.Errorf("numeric id: %q %v", id, err)
	}
}

func TestCreateDraftNotRetriedOn503(t *testing.T) {
	w, n := newWriter(t, func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(503) })
	_, err := w.CreatePaymentDraft(context.Background(), sampleReq("1"))
	if err == nil || n.Load() != 1 || DraftOutcomeOf(err) {
		t.Fatalf("err=%v n=%d", err, n.Load())
	}
}

func TestCreateDraftRetriedOn429(t *testing.T) {
	var calls atomic.Int32
	w2, n2 := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if len(b) == 0 {
			t.Error("empty body on attempt")
		}
		if calls.Add(1) == 1 {
			rw.Header().Set("Retry-After", "0")
			rw.WriteHeader(429)
			return
		}
		rw.WriteHeader(201)
		rw.Write([]byte(`{"id":"d-2"}`))
	})
	id, err := w2.CreatePaymentDraft(context.Background(), sampleReq("1"))
	if err != nil || id != "d-2" || n2.Load() != 2 {
		t.Fatalf("%q %v %d", id, err, n2.Load())
	}
}

func TestCreateDraftTransportErrorNotRetried(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		n.Add(1)
		conn, _, _ := rw.(http.Hijacker).Hijack()
		if conn != nil {
			conn.Close()
		}
	}))
	defer srv.Close()
	w := NewDraftWriter(srv.URL, "k", srv.Client())
	_, err := w.CreatePaymentDraft(context.Background(), sampleReq("1"))
	if err == nil || n.Load() != 1 || DraftOutcomeOf(err) {
		t.Fatalf("err=%v n=%d", err, n.Load())
	}
}

func TestDraftOutcomeClassification(t *testing.T) {
	for _, s := range []int{400, 401, 403, 404, 422, 429} {
		if !DraftOutcomeOf(&APIError{Status: s}) {
			t.Errorf("%d should be definite", s)
		}
	}
	for _, s := range []int{408, 409, 500, 502, 503} {
		if DraftOutcomeOf(&APIError{Status: s}) {
			t.Errorf("%d should be unknown", s)
		}
	}
	if DraftOutcomeOf(context.DeadlineExceeded) || DraftOutcomeOf(errors.New("x")) || DraftOutcomeOf(nil) {
		t.Error("non-API errors are unknown")
	}
}

func TestDeleteDraftPathEscapesID(t *testing.T) {
	var path string
	w, n := newWriter(t, func(rw http.ResponseWriter, r *http.Request) { path = r.URL.EscapedPath(); rw.WriteHeader(204) })
	if err := w.DeletePaymentDraft(context.Background(), "abc-123"); err != nil || path != "/payment-drafts/abc-123" {
		t.Fatal(err, path)
	}
	for _, bad := range []string{"a/b", "..", "a b", "a?x=1", "", strings.Repeat("a", 65), "a%2fb"} {
		before := n.Load()
		if err := w.DeletePaymentDraft(context.Background(), bad); err == nil || n.Load() != before {
			t.Errorf("id %q accepted", bad)
		}
	}
}

func TestDeleteDraft204AndNotFound(t *testing.T) {
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "gone") {
			rw.WriteHeader(404)
			return
		}
		rw.WriteHeader(204)
	})
	if err := w.DeletePaymentDraft(context.Background(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := w.DeletePaymentDraft(context.Background(), "gone"); !IsNotFound(err) {
		t.Fatal(err)
	}
}

func TestListDraftsUsesSourceAPI(t *testing.T) {
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payment-drafts" || r.URL.Query().Get("source") != "api" {
			t.Errorf("bad url %s", r.URL)
		}
		rw.Write([]byte(`{"payment_orders":[{"id":"d1","scheduled_for":"2030-01-01","title":"t","payments_count":1,"source":"api"}]}`))
	})
	got, err := w.ListPaymentDrafts(context.Background())
	if err != nil || len(got) != 1 || got[0] != (PaymentDraftInfo{ID: "d1", Title: "t", ScheduledFor: "2030-01-01", Source: "api", PaymentsCount: 1}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestGetDraftNotFound(t *testing.T) {
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/none") {
			rw.WriteHeader(404)
			return
		}
		rw.Write([]byte(`{"title":"t","source":"api","payments":[{}]}`))
	})
	if _, found, err := w.GetPaymentDraft(context.Background(), "none"); found || err != nil {
		t.Fatal(found, err)
	}
	d, found, err := w.GetPaymentDraft(context.Background(), "d9")
	if !found || err != nil || d.ID != "d9" || d.PaymentsCount != 1 || d.Title != "t" {
		t.Fatalf("%+v %v %v", d, found, err)
	}
}

func TestWriteErrorsHideKeyAndNameWriteKeyEnv(t *testing.T) {
	w, _ := newWriter(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(401)
		rw.Write([]byte(`{"message":"no"}`))
	})
	err := w.DeletePaymentDraft(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "REVOLUT_WRITE_API_KEY") || strings.Contains(err.Error(), "wkey-secret") {
		t.Fatal(err)
	}
	c := newTest(t, func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(401) })
	if _, err := c.ListAccounts(context.Background()); err == nil || !strings.Contains(err.Error(), "REVOLUT_API_KEY") || strings.Contains(err.Error(), "WRITE") {
		t.Fatal(err)
	}
}
