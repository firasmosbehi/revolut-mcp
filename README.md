# revolut-mcp

A local (stdio only) MCP server for the **Revolut Business API**, written in Go. It lets an AI assistant read balances and transactions, analyse spending and, if you opt in, prepare payment drafts.

> **Not yet run against the real Revolut API, sandbox included.** It is tested against fakes and local test servers; request signing also matches Revolut's published vectors. See [what is not verified](CHANGELOG.md#not-yet-verified).

Not affiliated with or endorsed by Revolut.

## Safety model

- Read-only unless payment drafts are explicitly enabled.
- It cannot move money. At most it creates or deletes its own payment drafts, within a policy file you write. A person sends them in the Revolut Business app.
- Sandbox unless `REVOLUT_ENV=production`.
- Merchant names, references and counterparty names are untrusted text and are returned as data.
- Every tool call is written to a local audit log.

Limits do not protect against a process that can run commands as your user. Read the threat model in [docs/payment-drafts-setup.md](docs/payment-drafts-setup.md) before enabling drafts.

## Requirements

- macOS or Linux.
- A Revolut Business account with API access (personal accounts have no public API), and a key from the [API Console](https://developer.revolut.com/console). A free sandbox account works. [Offline mode](docs/tools.md#offline-mode-and-statement-import) needs only a Business statement CSV.

## Install

Download the archive for your system and `SHA256SUMS` from the [releases page](https://github.com/firasmosbehi/revolut-mcp/releases), check it (`shasum -a 256 -c SHA256SUMS --ignore-missing`) and unpack it. The macOS binaries are not notarised, so macOS may block a downloaded one; building from source avoids that.

Or build from source with the Go version in `go.mod`:

```sh
go build -o revolut-mcp ./cmd/revolut-mcp
```

## Run

Keep the API key in your OS keychain and start the server through a wrapper script, never from a key in a client config file. Configuration and the wrapper are in [docs/tools.md](docs/tools.md#configuration).

## Documentation

- [Tools, resources, key permissions, offline mode and configuration](docs/tools.md)
- [Payment drafts setup and threat model](docs/payment-drafts-setup.md)
- [Request signing](docs/revolut-signing.md)
- [Changelog](CHANGELOG.md)

## Development

```sh
go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test ./...
```

Sandbox tests are skipped unless `REVOLUT_SANDBOX_TEST=1` or `REVOLUT_SANDBOX_WRITE_TEST=1` is set with sandbox credentials.

## License

[MIT](LICENSE)
