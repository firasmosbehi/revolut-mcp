// Command revolut-mcp is a read-only stdio MCP server for the Revolut Business API.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/firasmosbehi/revolut-mcp/internal/audit"
	"github.com/firasmosbehi/revolut-mcp/internal/config"
	"github.com/firasmosbehi/revolut-mcp/internal/mcpserver"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
	"github.com/firasmosbehi/revolut-mcp/internal/service"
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

	svc := service.New(revolut.New(cfg.BaseURL, cfg.APIKey, nil))
	slog.Info("starting", "env", cfg.Env)
	return mcpserver.New(svc, log).Run(ctx, &mcp.StdioTransport{})
}
