package revolut

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A throwaway test key: a fixed seed of 32 'k' bytes. Never a real key.
var testSeed = bytes.Repeat([]byte("k"), ed25519.SeedSize)

func writeKey(t *testing.T, key any, mode os.FileMode) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "k")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "private.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func testSigner(t *testing.T) (*Signer, ed25519.PublicKey) {
	t.Helper()
	k := ed25519.NewKeyFromSeed(testSeed)
	s, err := LoadSigner(writeKey(t, k, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	return s, k.Public().(ed25519.PublicKey)
}

func TestSigningMessageMatchesDocumentedLayout(t *testing.T) {
	got := string(signingMessage("1783616701644", "GET", "/api/1.0/team-members", "limit=10", []byte(`{"name":"John"}`)))
	want := `1783616701644GET/api/1.0/team-memberslimit=10{"name":"John"}`
	if got != want {
		t.Fatalf("got %s", got)
	}
}

// The expected value was produced independently with Node's crypto module.
func TestSignaturePinnedVector(t *testing.T) {
	s, _ := testSigner(t)
	got := base64.StdEncoding.EncodeToString(s.sign(signingMessage("1783616701644", "GET", "/api/1.0/team-members", "limit=10", nil)))
	if got != pinnedSignature {
		t.Fatalf("got %s", got)
	}
}

// verifying server: rebuilds the message from what actually arrived.
func verifyingServer(t *testing.T, pub ed25519.PublicKey, statuses ...int) (*httptest.Server, *[]string) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get("Revolut-Api-Timestamp")
		sig, err := base64.StdEncoding.DecodeString(r.Header.Get("Revolut-Api-Signature"))
		path, query, _ := strings.Cut(r.RequestURI, "?")
		if err != nil || !ed25519.Verify(pub, []byte(ts+r.Method+path+query+string(body)), sig) {
			t.Errorf("bad signature for %s %s", r.Method, r.RequestURI)
		}
		if ms, _ := strconv.ParseInt(ts, 10, 64); time.Since(time.UnixMilli(ms)).Abs() > time.Minute {
			t.Errorf("timestamp %q is not current Unix milliseconds", ts)
		}
		seen = append(seen, ts+" "+r.Method+" "+r.RequestURI)
		if len(seen) <= len(statuses) {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(statuses[len(seen)-1])
			return
		}
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":"d-1"}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			io.WriteString(w, `[]`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestSignedRequestsVerifyOnTheWire(t *testing.T) {
	s, pub := testSigner(t)
	srv, seen := verifyingServer(t, pub)
	ctx := context.Background()
	c := New(srv.URL+"/api/1.0", "k", nil).WithSigner(s)
	if _, err := c.ListTransactions(ctx, TxQuery{From: time.Now(), To: time.Now(), Account: "a b&c", Count: 5}); err != nil {
		t.Fatal(err)
	}
	_, _ = c.GetTransaction(ctx, "we/ird id") // escaped path segment; body decode result is irrelevant
	w := NewDraftWriter(srv.URL+"/api/1.0", "w", nil)
	w.WithSigner(s)
	if _, err := w.CreatePaymentDraft(ctx, PaymentDraftRequest{Title: "t", Payment: DraftPayment{Reference: "a <b> & c"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.DeletePaymentDraft(ctx, "d-1"); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 4 || !strings.Contains((*seen)[0], " GET /api/1.0/transactions?") {
		t.Fatal(*seen)
	}
}

func TestRetryIsReSigned(t *testing.T) {
	s, pub := testSigner(t)
	srv, seen := verifyingServer(t, pub, http.StatusTooManyRequests)
	c := New(srv.URL+"/api/1.0", "k", nil).WithSigner(s)
	if _, err := c.ListAccounts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 {
		t.Fatal(*seen)
	}
}

func TestNoSignerSendsNoSignatureHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"Revolut-Api-Timestamp", "Revolut-Api-Signature"} {
			if r.Header.Get(h) != "" {
				t.Error("unexpected header", h)
			}
		}
		io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "k", nil).WithSigner(nil).ListAccounts(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReadClientDoesNotFollowRedirect(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	s, _ := testSigner(t)
	if _, err := New(srv.URL, "k", &http.Client{}).WithSigner(s).ListAccounts(context.Background()); err == nil || hit {
		t.Fatalf("redirect followed (hit=%v, err=%v)", hit, err)
	}
}

func TestSignerNeverPrintsKey(t *testing.T) {
	s, _ := testSigner(t)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "s", s, "v", *s)
	j, _ := json.Marshal(s)
	c := New("http://x", "k", nil).WithSigner(s)
	out := fmt.Sprintf("%v %+v %#v %v %v %+v %#v", s, s, s, *s, *c, c, *c) + buf.String() + string(j)
	k := ed25519.NewKeyFromSeed(testSeed)
	for _, leak := range []string{"kkkk", "107 107", "0x6b, 0x6b", base64.StdEncoding.EncodeToString(testSeed)[:16], fmt.Sprint([]byte(k[:8]))[1:20]} {
		if strings.Contains(out, leak) {
			t.Fatalf("key material in output: %q", leak)
		}
	}
}

func TestLoadSignerRejectsBadFiles(t *testing.T) {
	good := ed25519.NewKeyFromSeed(testSeed)
	loose := writeKey(t, good, 0o600)
	os.Chmod(loose, 0o640)
	if _, err := LoadSigner(loose); err == nil {
		t.Error("group-readable key accepted")
	}
	garbage := writeKey(t, good, 0o600)
	os.WriteFile(garbage, []byte("SECRETCONTENT"), 0o600)
	if _, err := LoadSigner(garbage); err == nil || strings.Contains(err.Error(), "SECRETCONTENT") {
		t.Error("garbage:", err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSigner(writeKey(t, ec, 0o600)); err == nil {
		t.Error("non-Ed25519 key accepted")
	}
	if _, err := LoadSigner(filepath.Join(t.TempDir(), "none.pem")); err == nil {
		t.Error("missing file accepted")
	}
}

const pinnedSignature = "WtHpixyYbEzgqFw0/XTvMkFbiOeaIf80igSl4UqZAOnJls/FrYITOumvVo8O1DHO0/GlRFdAWTLnQN0HPb1RCA=="

func TestSigningKeyErrorsDoNotEchoThePathValue(t *testing.T) {
	// Someone pastes the key itself into the *_PATH variable.
	_, err := LoadSigner("-----BEGIN PRIVATE KEY-----\nFAKESECRET\n-----END PRIVATE KEY-----")
	if err == nil || strings.Contains(err.Error(), "FAKESECRET") {
		t.Fatal(err)
	}
}

func TestClientNeverPrintsAPIKey(t *testing.T) {
	c := New("http://x", "sk-very-secret", nil)
	w := NewDraftWriter("http://x", "sk-very-secret", nil)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "c", c, "w", w)
	out := fmt.Sprintf("%v %+v %#v %v %+v %#v %+v %+v", c, c, c, *c, *c, *c, w, *w) + buf.String()
	if strings.Contains(out, "very-secret") {
		t.Fatal(out)
	}
}

func TestEachAttemptGetsAFreshTimestamp(t *testing.T) {
	s, _ := testSigner(t)
	var stamps []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stamps = append(stamps, r.Header.Get("Revolut-Api-Timestamp"))
		if len(stamps) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "k", nil).WithSigner(s).ListAccounts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(stamps) != 2 || stamps[0] == stamps[1] {
		t.Fatal(stamps)
	}
}

// Revolut's published verification vectors with their demo key ("for testing
// only"), from "Make a request > Verify your signature". Ed25519 is
// deterministic, so our signatures must match theirs byte for byte. This goes
// through apply, so it also covers how path and query are taken from a request.
func TestRevolutPublishedVectors(t *testing.T) {
	block, _ := pem.Decode([]byte("-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIJlVQCVDhqI3k4Z4DXDydAu7Mtzgu+EWRClctYhXn/MK\n-----END PRIVATE KEY-----\n"))
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	s, err := LoadSigner(writeKey(t, k, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct{ method, target, body, want string }{
		{"GET", "/api/1.0/team-members", "", "XVZerlAdz6IyfC5jidsDqJf4AO8g1dx5BwFMUwO4DmoJqXrj/Q5VPOk3pf4cJl9B9cGgBNAzao9bsv/O2ADuDg=="},
		{"GET", "/api/1.0/team-members?limit=10", "", "kj57qIVzIH12gfaxkxUzFOMbD/KnASmPpRx49AJdUcS+Uhpp9Iowd1fGd3kJ/iFTgADiITLUnZ1udtf7Z0LFAw=="},
		{"GET", "/api/1.0/team-members/76969b71-a123-42dc-b874-a34688d7bba4", "", "5pGo0qVGzDMXBuhf80RZs4Q04h96pxqyP5OgvUgFLO0DbLkBQrUP/M8pb1j1PNZzP7Ruj+R2iZvGBJcI5qBNAQ=="},
		{"POST", "/api/1.0/accounting-categories", `{"code":"123","name":"Office supplies"}`, "WVTwvOLip4oPPCPwyzJb/bIxAkTQoIGcPfEyDSiIj4qLYzS30kKC9du6vdV6KemGQJJ/IKFt9c/q1S1stvWvAg=="},
		{"POST", "/api/1.0/label-groups/8b8e3a86-21c4-4b5a-9e6f-0e8f7d6c5b4a/labels", `{"name":"Communications"}`, "+EZA2SyGtIFRqm59J8qrDba1XIN4oODE5hYHNRMRQbRISNcTwCdupRLsmC13LUH/gijrDyeSNvR090HmxeZNAA=="},
	} {
		req, err := http.NewRequest(v.method, "https://b2b.revolut.com"+v.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		s.apply(req, []byte(v.body), time.UnixMilli(1783616701644))
		if got := req.Header.Get("Revolut-Api-Signature"); got != v.want {
			t.Errorf("%s %s: got %s", v.method, v.target, got)
		}
	}
}
