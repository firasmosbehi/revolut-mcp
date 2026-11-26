package revolut

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"github.com/firasmosbehi/revolut-mcp/internal/securefile"
)

// Signer adds Revolut's Ed25519 request signature. The private key lives only
// inside the closure, so no formatting or logging of a Signer can print it.
type Signer struct{ sign func([]byte) []byte }

// LoadSigner reads a PKCS#8 PEM Ed25519 private key from a private file.
func LoadSigner(path string) (*Signer, error) {
	raw, err := securefile.Read(path)
	if err != nil {
		// Drop the path from OS errors: someone may have pasted the key itself
		// into the *_PATH variable, and stderr is usually logged.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("signing key: %w", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("signing key: not an unencrypted PKCS#8 PEM private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("signing key: cannot parse PKCS#8 private key")
	}
	key, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("signing key: not an Ed25519 key")
	}
	return &Signer{sign: func(m []byte) []byte { return ed25519.Sign(key, m) }}, nil
}

// signingMessage is Revolut's "Message construction": timestamp, method, path
// from /api, query without "?", body, concatenated with no separators.
// See docs/revolut-signing.md.
func signingMessage(ts, method, path, query string, body []byte) []byte {
	return append([]byte(ts+method+path+query), body...)
}

// apply signs exactly what req will put on the wire; body must be its payload.
func (s *Signer) apply(req *http.Request, body []byte, now time.Time) {
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	msg := signingMessage(ts, req.Method, req.URL.EscapedPath(), req.URL.RawQuery, body)
	req.Header.Set("Revolut-Api-Timestamp", ts)
	req.Header.Set("Revolut-Api-Signature", base64.StdEncoding.EncodeToString(s.sign(msg)))
}

// WithSigner makes the client sign every request. A nil signer means unsigned.
func (c *Client) WithSigner(s *Signer) *Client {
	c.signer = s
	return c
}
