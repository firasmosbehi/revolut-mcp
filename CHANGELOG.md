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

### Verified on the Revolut sandbox

- The live read tools, both resources, transaction sync (a second run adds no duplicates) and the local analysis tools ran against sandbox data.
- Payment drafts: create, scheduled create, list, read and delete, with a key limited to Payment drafts: Write. Through the MCP tools, a repeated request returned the same draft, and an amount over the cap, an unlisted payee and an unknown draft id were refused.
- Request signing: signed draft requests were accepted, and the sandbox rejected a deliberately wrong signature.
- The sandbox rate limits short bursts without saying when to retry. Sync now asks for 90 days per request (it was 7), and retries wait longer each time.

### Not yet verified

- Nothing has run against production.
- The sandbox data set is small, so a window with 1000 or more transactions has only been tested against fakes.
- Sending a draft created by this server from the Revolut Business app.
- The statement CSV layout is not published by Revolut and has not been tested against a real export.
- Per-tool read key permissions other than Accounts: the sandbox run used a full-access read key.
