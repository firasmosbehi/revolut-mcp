// Package config loads settings from the environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

const redacted = "[REDACTED]"

// Secret is a string that never prints, logs or marshals its value.
// Use Reveal at the single point where the raw value is needed.
type Secret string

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
func (s Secret) Reveal() string             { return string(s) }

type Config struct {
	Env       string
	BaseURL   string
	APIKey    Secret
	AuditPath string
	DBPath    string
	ExportDir string

	// Payment drafts (see docs/superpowers/specs). Write key is used only by the DraftWriter.
	EnableDrafts    bool
	WriteKey        Secret
	PolicyPath      string
	AllowProdWrites bool

	// Request signing, per API key. Empty means that key is not signed.
	SigningKeyPath      string
	WriteSigningKeyPath string
}

var baseURLs = map[string]string{
	"sandbox":    "https://sandbox-b2b.revolut.com/api/1.0",
	"production": "https://b2b.revolut.com/api/1.0",
}

// Load reads config via getenv. Sandbox unless REVOLUT_ENV=production.
func Load(getenv func(string) string) (Config, error) {
	env := getenv("REVOLUT_ENV")
	if env == "" {
		env = "sandbox"
	}
	base, ok := baseURLs[env]
	if !ok {
		return Config{}, fmt.Errorf("REVOLUT_ENV must be \"sandbox\" or \"production\", got %q", env)
	}
	key := getenv("REVOLUT_API_KEY")
	if key == "" {
		return Config{}, errors.New("REVOLUT_API_KEY is required")
	}
	pathOr := pathResolver(getenv)
	audit, err := pathOr("REVOLUT_MCP_AUDIT", "audit.jsonl")
	if err != nil {
		return Config{}, err
	}
	db, err := pathOr("REVOLUT_MCP_DB", "revolut-"+env+".db")
	if err != nil {
		return Config{}, err
	}
	exp, err := pathOr("REVOLUT_MCP_EXPORT_DIR", "exports")
	if err != nil {
		return Config{}, err
	}
	pol, err := pathOr("REVOLUT_MCP_POLICY", "policy.json")
	if err != nil {
		return Config{}, err
	}
	enable, err := flag(getenv, "REVOLUT_ENABLE_PAYMENT_DRAFTS")
	if err != nil {
		return Config{}, err
	}
	prodW, err := flag(getenv, "REVOLUT_ALLOW_PRODUCTION_WRITES")
	if err != nil {
		return Config{}, err
	}
	wkey := getenv("REVOLUT_WRITE_API_KEY")
	if enable {
		if wkey == "" {
			return Config{}, errors.New("REVOLUT_WRITE_API_KEY is required when payment drafts are enabled")
		}
		if wkey == key {
			return Config{}, errors.New("REVOLUT_WRITE_API_KEY must differ from REVOLUT_API_KEY")
		}
		if env == "production" && !prodW {
			return Config{}, errors.New("payment drafts in production require REVOLUT_ALLOW_PRODUCTION_WRITES=1")
		}
	}
	return Config{Env: env, BaseURL: base, APIKey: Secret(key), AuditPath: audit, DBPath: db, ExportDir: exp,
		EnableDrafts: enable, WriteKey: Secret(wkey), PolicyPath: pol, AllowProdWrites: prodW,
		SigningKeyPath: getenv("REVOLUT_SIGNING_KEY_PATH"), WriteSigningKeyPath: getenv("REVOLUT_WRITE_SIGNING_KEY_PATH")}, nil
}

// pathResolver returns the env value, else a file under the user config dir.
func pathResolver(getenv func(string) string) func(string, ...string) (string, error) {
	dir, dirErr := os.UserConfigDir()
	return func(key string, elems ...string) (string, error) {
		if v := getenv(key); v != "" {
			return v, nil
		}
		if dirErr != nil {
			return "", fmt.Errorf("resolve %s default: %w", key, dirErr)
		}
		return filepath.Join(append([]string{dir, "revolut-mcp"}, elems...)...), nil
	}
}

// ImportEnv tags the database holding imported statements. The store refuses
// to open a database under another tag, so imported and synced rows never mix.
const ImportEnv = "import"

// Offline is the configuration for imported statements: no API key, no network.
type Offline struct{ DBPath, AuditPath, ExportDir string }

// IsOffline reports whether REVOLUT_OFFLINE=1 is set.
func IsOffline(getenv func(string) string) (bool, error) {
	on, err := flag(getenv, "REVOLUT_OFFLINE")
	if err != nil || !on {
		return false, err
	}
	if v := getenv("REVOLUT_ENABLE_PAYMENT_DRAFTS"); v != "" && v != "0" {
		return false, errors.New("REVOLUT_OFFLINE=1 cannot be combined with payment drafts")
	}
	return true, nil
}

// LoadOffline resolves the paths used by offline mode and the import command.
func LoadOffline(getenv func(string) string) (Offline, error) {
	pathOr := pathResolver(getenv)
	var c Offline
	var err error
	if c.DBPath, err = pathOr("REVOLUT_MCP_IMPORT_DB", "revolut-"+ImportEnv+".db"); err != nil {
		return c, err
	}
	if c.AuditPath, err = pathOr("REVOLUT_MCP_AUDIT", "audit.jsonl"); err != nil {
		return c, err
	}
	c.ExportDir, err = pathOr("REVOLUT_MCP_EXPORT_DIR", "exports")
	return c, err
}

// flag parses a gate variable: "" or "0" is false, "1" is true, anything else is an error.
func flag(getenv func(string) string, name string) (bool, error) {
	switch getenv(name) {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	}
	return false, fmt.Errorf("%s must be empty, \"0\" or \"1\"", name)
}
