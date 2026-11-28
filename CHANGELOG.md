# Changelog

## 0.1.0

First version.

- Live read-only tools: accounts, transactions, counterparties, exchange rates, plus account summary and monthly statement resources.
- Local analysis over a synced SQLite database: spending summary, recurring payments, anomalies, CSV export.
- Offline mode: import a Revolut Business statement CSV and analyse it without an API key.
- Optional payment drafts, off by default, limited by a policy file. A person sends them in the Revolut Business app.
- Optional Ed25519 request signing, matching Revolut's published verification vectors.
- Local audit log of every tool call.
- macOS and Linux builds. Windows is not supported.

### Not yet verified

- No request has been run against the real Revolut API, sandbox included.
- The statement CSV layout is not published by Revolut and has not been tested against a real export.
- Per-tool key permissions, other than Accounts, have not been confirmed.
