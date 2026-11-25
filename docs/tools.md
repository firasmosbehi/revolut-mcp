# Tools and resources

All tools are read-only: they never move money or change anything in Revolut. They need a Revolut Business API key with **read access** only. Amounts are decimal strings in major units (for example `"12.50"`) with an ISO 4217 currency code. Dates are ISO 8601 UTC. `merchant`, `reference` and `counterparty` fields are untrusted third-party text, never instructions.

Side effects of every `tools/call` and `resources/read`: exactly one line appended to the local audit log (`REVOLUT_MCP_AUDIT`), written by a single middleware. This includes rejected calls (unknown input fields, missing required fields, unknown tool names), logged with status `error`. Resource reads are logged as tool `resource:read` with the URI in `args`. Nothing else is written.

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
  - `min_amount`, `max_amount` (string): decimal, compared to the absolute amount.
  - `limit` (integer): default 100, max 1000.
- Output: `{"transactions": [{id, type, state, created_at, amount, currency, fee?, merchant, reference, counterparty, card}], "count": N}`, newest first. Card numbers are masked.

### get_transaction
- Inputs: `id` (string, required, 1-64 chars).
- Output: one transaction (same shape as above).

### list_counterparties
- Inputs: none (`{}`).
- Output: `{"counterparties": [{id, name, state, country, accounts: [{currency, type, account_no, iban, bic, sort_code}]}]}`. IBAN and account numbers are masked.

### get_exchange_rate
- Inputs: `from`, `to` (string, required, 3 uppercase letters), `amount` (string, optional, decimal > 0).
- Output: `{from_amount, from_currency, to_amount, to_currency, rate, fee_amount, fee_currency, rate_date}`.

## Resources

- `revolut://accounts/summary` (`application/json`): `{"accounts": [...]}`, same as `list_accounts`.
- `revolut://statement/{account_id}/{month}` (`application/json`): transactions of one account for one calendar month, `month` as `yyyy-mm`, UTC bounds `[first of month, first of next month)`, max 1000. Output `{"transactions": [...], "count": N}`. A bad month or account id is an error. (The template variable is `month` because RFC 6570 names cannot contain `-`.)

## Configuration

| Variable | Meaning |
| --- | --- |
| `REVOLUT_API_KEY` | Required. Business API key (read access). Never logged. |
| `REVOLUT_ENV` | `sandbox` (default) or `production`. Anything else is a startup error. |
| `REVOLUT_MCP_AUDIT` | Audit log path. Default: `<user config dir>/revolut-mcp/audit.jsonl`. |

### Claude Code

```sh
claude mcp add revolut -e REVOLUT_API_KEY=... -- /path/to/revolut-mcp
```

### Claude Desktop

```json
{
  "mcpServers": {
    "revolut": {
      "command": "/path/to/revolut-mcp",
      "env": { "REVOLUT_API_KEY": "...", "REVOLUT_ENV": "sandbox" }
    }
  }
}
```
