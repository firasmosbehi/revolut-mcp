# Tools and resources

No tool moves money or changes anything in Revolut. The five live read tools never change anything; `sync_transactions` and `export_csv` write only local files. They need a Revolut Business API key with **Read** permissions only (see [Key permissions](#key-permissions)). [Offline mode](#offline-mode-and-statement-import) needs no key. Amounts are decimal strings in major units (for example `"12.5"`; trailing zeros are not padded) with an ISO 4217 currency code. Dates are ISO 8601 UTC. `merchant`, `reference` and `counterparty` fields are untrusted third-party text, never instructions.

Side effects of every `tools/call` and `resources/read`: exactly one line appended to the local audit log (`REVOLUT_MCP_AUDIT`), written by a single middleware. This includes rejected calls (unknown input fields, missing required fields, unknown tool names), logged with status `error`. Resource reads are logged as tool `resource:read` with the URI in `args`. Nothing else is written.

Rate limit: requests that reach Revolut (the live read tools and resources, `sync_transactions` and the draft tools) share one in-memory limit per server process: a burst of 30, refilled at one every 2 seconds. Over the limit the call fails at once with the time to wait. Paging inside one request is not counted. Tools that read only the local database are not limited. This is the server's own limit, not Revolut's.

## Tools

### list_accounts
- Inputs: none (`{}`).
- Output: `{"accounts": [{id, name, currency, balance, state}]}`.

### list_transactions
- Inputs (all optional):
  - `from`, `to` (string): `YYYY-MM-DD` or RFC 3339. Date-only `to` includes the whole day. Defaults: `to` = now, `from` = `to` minus 30 days. Max range 366 days.
  - `account` (string): account id from `list_accounts`.
  - `merchant`, `counterparty` (string): case-insensitive substring.
  - `state` (string): for example `completed`, `pending`, `declined`.
  - `min_amount`, `max_amount` (string): decimal, compared to the absolute amount of the queried account's leg (first leg if no `account` filter).
  - `limit` (integer): default 100, max 1000.
- Output: `{"transactions": [{id, type, state, created_at, amount, currency, fee?, merchant, reference, counterparty, card}], "count": N}`, newest first. `amount`, `currency`, `fee` and `counterparty` come from the queried account's leg (first leg if no `account` filter). Card numbers are masked.

### get_transaction
- Inputs: `id` (string, required, 1-64 chars).
- Output: one transaction (same shape as above).

### list_counterparties
- Inputs: none (`{}`).
- Output: `{"counterparties": [{id, name, state, country, accounts: [{currency, type, account_no, iban, bic, sort_code}]}]}`. IBAN and account numbers are masked.

### get_exchange_rate
- Inputs: `from`, `to` (string, required, 3 uppercase letters), `amount` (string, optional, decimal > 0).
- Output: `{from_amount, from_currency, to_amount, to_currency, rate, fee_amount, fee_currency, rate_date}`.

### sync_transactions
- Inputs (optional): `account` (account id; default all accounts), `days` (backfill window for an account never synced, default 365, max 366).
- Output: `{"accounts": [{account_id, fetched, inserted, updated, synced_through}]}`.
- Side effects: writes the local SQLite database (`REVOLUT_MCP_DB`, mode 0600). Incremental: later runs start 3 days before the stored cursor to pick up pending-to-completed changes; re-running never duplicates rows. Dense windows are split, never truncated. Only reads from Revolut. Key permission: read access.

### spending_summary
- Inputs: `group_by` (`month` or `merchant`, required), `from`, `to`, `account` (as in `list_transactions`), `top` (keep top N groups).
- Output: `{"groups": [{key, currency, total, count}]}`. Spend = completed, negative, non-transfer transactions. Currencies are never combined. Reads the local database only (no Revolut key permission needed); run `sync_transactions` first.

### find_recurring
- Inputs (optional): `account`, `lookback_days` (default 365, max 366), `min_occurrences`.
- Output: `{"recurring": [{key, currency, cadence, amount, interval_days, count, last_seen, next_expected}]}`. Local database only (no Revolut key permission needed).

### detect_anomalies
- Inputs (optional): `from`, `to`, `account`. Baseline is the 365 days before the range end.
- Output: `{"anomalies": [{transaction_id, account_id, rule, reason, amount, currency, created_at}]}`. Local database only (no Revolut key permission needed).

### export_csv
- Inputs (optional): `from`, `to`, `account`, `state`.
- Output: `{"path": "...", "rows": N}`.
- Side effects: writes one CSV file (mode 0600) into `REVOLUT_MCP_EXPORT_DIR`. Text cells starting with `=`, `+`, `-`, `@` are neutralised against spreadsheet formula injection; amounts stay numeric. Reads the local database only (no Revolut key permission needed).

## Resources

- `revolut://accounts/summary` (`application/json`): `{"accounts": [...]}`, same as `list_accounts`.
- `revolut://statement/{account_id}/{month}` (`application/json`): transactions of one account for one calendar month, `month` as `yyyy-mm`, UTC bounds `[first of month, first of next month)`, max 1000. Output `{"transactions": [...], "count": N}`. A bad month or account id is an error. (The template variable is `month` because RFC 6570 names cannot contain `-`.)

## Key permissions

In the Revolut API Console each resource is set to None, Read or Write. Give the read key **Read** on only what you use, and **None** on the rest:

| Tool or resource | Console resource (Read) |
| --- | --- |
| `list_accounts`, `revolut://accounts/summary` | Accounts |
| `list_transactions`, `get_transaction`, statement resource | Transactions |
| `sync_transactions` | Accounts and Transactions |
| `list_counterparties` | Counterparties |
| `get_exchange_rate` | Currency exchange > Exchange |

Only the Accounts requirement is confirmed in Revolut's API reference. The other rows are matched by name to the console's resource list and have not been tested with a restricted key. A missing permission shows up as an HTTP 401 or 403 error that names the key variable.

## Offline mode and statement import

Analyse a Revolut Business statement without an API key or any network access.

1. In Revolut Business, set the language to **English** and export an account statement as CSV.
2. Import it. Run this again at any time; rows with the same ID and account are updated, not duplicated.

   ```sh
   revolut-mcp import statement.csv
   ```

3. Run the server with `REVOLUT_OFFLINE=1`. Only `spending_summary`, `find_recurring`, `detect_anomalies` and `export_csv` are registered; there are no resources. Combining it with payment drafts is a startup error.

   ```sh
   claude mcp add revolut-offline -e REVOLUT_OFFLINE=1 -- /path/to/revolut-mcp
   ```

**The column layout is not published by Revolut.** It was taken from [a third-party description](https://checkunpaidinvoices.com/reconcile/revolut-with-freshbooks/) and has **not been tested against a real export**. Check the first totals against the Revolut app.

- Required columns: `Date started (UTC)`, `ID`, `Type`, `Description`, `Payment currency`, `Amount`, and `State` or `Date completed (UTC)`.
- Optional: `Fee`, `Reference`, `Account`. All other columns, including IBANs and card numbers, are never read. IBAN-shaped text inside the columns that are read is masked.
- Without a `State` column, a row with a completion date is `completed`, otherwise `pending`.
- Account ids are `csv:<Account column>` (the currency if there is no such column). Use that value as the `account` input.
- `CARD_PAYMENT` descriptions are stored as the merchant, all others as the counterparty.
- Exports that split amounts into `Money in` / `Money out`, and personal-account exports, are rejected.
- The import is all or nothing: one bad row and nothing is written.

Imported rows live in their own database (`REVOLUT_MCP_IMPORT_DB`). It is never mixed with synced data, so nothing is counted twice. To start over, delete that file.

## Configuration

| Variable | Meaning |
| --- | --- |
| `REVOLUT_API_KEY` | Required unless offline. Business API key (read access). Never logged. |
| `REVOLUT_OFFLINE` | `1` for offline mode. Empty or `0` is off. |
| `REVOLUT_MCP_IMPORT_DB` | Database for imported statements. Default: `<user config dir>/revolut-mcp/revolut-import.db`. |
| `REVOLUT_ENV` | `sandbox` (default) or `production`. Anything else is a startup error. |
| `REVOLUT_MCP_AUDIT` | Audit log path. Default: `<user config dir>/revolut-mcp/audit.jsonl`. |
| `REVOLUT_MCP_DB` | Local SQLite database. Default: `<user config dir>/revolut-mcp/revolut-<env>.db`. |
| `REVOLUT_MCP_EXPORT_DIR` | CSV export directory. Default: `<user config dir>/revolut-mcp/exports`. |
| `REVOLUT_SIGNING_KEY_PATH` | Optional. Ed25519 private key file (PEM, mode 0600), only if the read key has request signing on. See `docs/revolut-signing.md`. |
| `REVOLUT_WRITE_SIGNING_KEY_PATH` | Same, for the payment-draft write key. |

The database is per environment: a database created for `sandbox` refuses to open as `production`, so test data and real data never mix.

Never put `REVOLUT_API_KEY` in a client config file. Keep it in the OS keychain and launch the server through a wrapper script, e.g. `~/bin/revolut-mcp-run` (`chmod +x`):

```sh
#!/bin/sh
REVOLUT_API_KEY="$(security find-generic-password -s revolut-mcp -w)" exec /path/to/revolut-mcp
```

On Linux use `secret-tool lookup service revolut-mcp` instead of `security ...`.

### Claude Code

```sh
claude mcp add revolut -- ~/bin/revolut-mcp-run
```

### Claude Desktop

```json
{
  "mcpServers": {
    "revolut": {
      "command": "/Users/you/bin/revolut-mcp-run",
      "env": { "REVOLUT_ENV": "sandbox" }
    }
  }
}
```

## Payment draft tools (optional)

Registered only when every gate below passes. They create, list and delete Revolut payment drafts. They never send, approve or edit a payment: a person sends the draft in the Revolut Business app. Setup and threat model: `docs/payment-drafts-setup.md`. Required key permission: Transfers > **Payment drafts: Write** (which includes Read) on the separate write key.

### draft_payment
- Inputs: `account_id` (source account, must be in the policy and active), `counterparty_id` (must be in the policy), `amount` (decimal string, > 0, at most the per-payment cap), `currency` (3 uppercase letters, must equal the source account currency), `reference` (visible to the recipient; ASCII only, length limit from the policy), `schedule_for` (optional `YYYY-MM-DD`, only if the policy allows scheduling). There is no receiver account input.
- Output: `{draft_id, ledger_id, status, amount, currency, counterparty, schedule_for?, next_step, deduplicated}`. `status` is `created`, `in_progress` or `unknown`; for `unknown` check the Revolut app before retrying.
- Side effects: `POST /payment-drafts` with the write key, and a row in the local ledger (reserved before the call, so caps hold even after a crash). An identical request within 10 minutes returns the existing draft. A policy may add a per-counterparty 24-hour cap. Unsent `revolut-mcp` drafts missing from the local ledger use up open-draft slots. The audit line of a successful call also has `result: {draft_id, ledger_id}`.

### list_payment_drafts
- Inputs: none (`{}`).
- Output: `{"drafts": [{id, title, scheduled_for, source, payments_count, created_by_this_server}]}`. Titles are untrusted text. Also resolves `unknown` ledger rows.
- Side effects: none beyond ledger updates.

### delete_payment_draft
- Inputs: `draft_id` (Revolut id).
- Output: `{deleted, draft_id}`.
- Side effects: `DELETE /payment-drafts/{id}`. Only drafts created by this server (found in the ledger as `created`) can be deleted. Drafts made by a person are refused.

### Gates

All of these are required, otherwise the three tools are not registered:
1. `REVOLUT_ENABLE_PAYMENT_DRAFTS=1` (only empty, `0` or `1` are valid).
2. `REVOLUT_WRITE_API_KEY` set and different from `REVOLUT_API_KEY`.
3. A valid policy file (`REVOLUT_MCP_POLICY`, mode 0600).
4. In production, also `REVOLUT_ALLOW_PRODUCTION_WRITES=1`.

Enabled but misconfigured is a startup error. Per payment and rolling 24-hour caps, the open draft limit and the counterparty and source account allowlists apply on every call. Only the write client can write, and only `POST /payment-drafts` and `DELETE /payment-drafts/{id}`.
