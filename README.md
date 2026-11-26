# revolut-mcp

A local (stdio only) MCP server for the **Revolut Business API**, written in Go. It lets an AI assistant read balances and transactions, analyse spending and, if you opt in, prepare payment drafts.

> **Not yet run against the real Revolut API, sandbox included.** Everything is tested against fakes and local test servers.

## Safety model

- Read-only unless payment drafts are explicitly enabled.
- It cannot move money. At most it creates or deletes its own payment drafts, within a policy file you write. A person sends them in the Revolut Business app.
- Sandbox unless `REVOLUT_ENV=production`.
- Merchant names, references and counterparty names are untrusted text and are returned as data.
- Every tool call is written to a local audit log.

Limits do not protect against a process that can run commands as your user. Read the threat model in [docs/payment-drafts-setup.md](docs/payment-drafts-setup.md) before enabling drafts.

## Requirements

A Revolut Business account with API access (personal accounts have no public API) and Go (version in `go.mod`).

## Build and run

```sh
go build -o revolut-mcp ./cmd/revolut-mcp
```

Keep the API key in your OS keychain and start the server through a wrapper script, never from a key in a client config file. Configuration and the wrapper are in [docs/tools.md](docs/tools.md).

## Documentation

- [Tools, resources and configuration](docs/tools.md)
- [Payment drafts setup and threat model](docs/payment-drafts-setup.md)
- [Request signing](docs/revolut-signing.md)

## Development

```sh
go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test ./...
```

Sandbox tests are skipped unless `REVOLUT_SANDBOX_TEST=1` or `REVOLUT_SANDBOX_WRITE_TEST=1` is set with sandbox credentials.
