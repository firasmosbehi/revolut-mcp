// Command revolut-mcp is a stdio MCP server (read-only towards Revolut unless payment drafts are enabled) for the Revolut Business API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/firasmosbehi/revolut-mcp/internal/audit"
	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/mcpserver"
	"github.com/firasmosbehi/revolut-mcp/internal/policy"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/service"
	"github.com/firasmosbehi/revolut-mcp/internal/store"
)

func main() {
	// stdout carries the MCP protocol; logs go to stderr.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "revolut-mcp:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err // messages never contain the key
	}
	log, err := audit.Open(cfg.AuditPath)
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	defer func() {
		if err := log.Close(); err != nil {
			slog.Error("close audit log", "err", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(cfg.DBPath, cfg.Env)
	if err != nil {
		return fmt.Errorf("open local database: %w", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Error("close database", "err", err)
		}
	}()

	readSigner, err := signer("REVOLUT_SIGNING_KEY_PATH", cfg.SigningKeyPath)
	if err != nil {
		return err
	}
	svc := service.New(revolut.New(cfg.BaseURL, cfg.APIKey, nil).WithSigner(readSigner)).WithStore(st, cfg.ExportDir)
	if cfg.EnableDrafts {
		pol, err := policy.Load(cfg.PolicyPath)
		if err != nil {
			return fmt.Errorf("payment draft policy: %w", err)
		}
		writer := revolut.NewDraftWriter(cfg.BaseURL, cfg.WriteKey, nil)
		writeSigner, err := signer("REVOLUT_WRITE_SIGNING_KEY_PATH", cfg.WriteSigningKeyPath)
		if err != nil {
			return err
		}
		writer.WithSigner(writeSigner)
		svc.WithDrafts(writer, pol)
		if !svc.DraftsEnabled() {
			return errors.New("payment drafts could not be enabled")
		}
	}
	slog.Info("starting", "env", cfg.Env)
	return mcpserver.New(svc, log).Run(ctx, &mcp.StdioTransport{})
}

// signer loads an optional signing key. An empty path means unsigned; a path
// that cannot be loaded is a startup error.
func signer(name, path string) (*revolut.Signer, error) {
	if path == "" {
		return nil, nil
	}
	s, err := revolut.LoadSigner(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return s, nil
}
