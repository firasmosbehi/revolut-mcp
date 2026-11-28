# Payment drafts setup

The server can prepare payments as **Revolut payment drafts**. It can create, list and delete drafts. It can never send, approve, edit or execute a payment, and has no code path to `/pay`, `/transfer`, `/exchange` or any draft edit endpoint. A person reviews each draft and sends it in the Revolut Business app. That click is the confirmation, and it happens outside the model.

The tools are off by default. See `docs/tools.md` for the tool reference.

## Threat model

**Protected:** a model that follows injected instructions (for example from a merchant name, a reference or a document). It can only call the three draft tools, only inside your policy, and a human must still send the draft. The worst case is an unwanted draft within your limits that you delete or simply do not send.

**Not protected:**
- Any process running as the same OS user with a shell or file access (for example a coding agent allowed to run the keychain command or edit `policy.json`). It can read the write key and edit the policy.
- The write key can also use Revolut's draft edit endpoints, and those work on drafts a person made in the app. This server never calls them, but a stolen key could.

Mitigations: run this server only in clients without shell access, give the key only the draft permission below, and turn on Revolut payment approval rules so a second person approves.

## 1. Create a separate API key

In the Revolut API Console create a new key, set Transfers > **Payment drafts** to **Write** (which includes Read) and every other resource to **None** (ticking Transfers preselects Read on some of them). The console then asks for a public signing key, so in production requests with this key must be signed: create a key pair and set `REVOLUT_WRITE_SIGNING_KEY_PATH` (see [request signing](revolut-signing.md#setup)). Do not reuse the read key: the server refuses to start if `REVOLUT_WRITE_API_KEY` equals `REVOLUT_API_KEY`. The read key stays read-only and can never write.

## 2. Environment variables

| Variable | Meaning |
| --- | --- |
| `REVOLUT_ENABLE_PAYMENT_DRAFTS` | `1` to enable. Empty or `0` is off. Any other value is a startup error. |
| `REVOLUT_WRITE_API_KEY` | The draft key from step 1. Required when enabled, must differ from `REVOLUT_API_KEY`. Never logged. |
| `REVOLUT_MCP_POLICY` | Policy file path. Default: `<user config dir>/revolut-mcp/policy.json`. |
| `REVOLUT_ALLOW_PRODUCTION_WRITES` | `1` is also required when `REVOLUT_ENV=production`. |
| `REVOLUT_WRITE_SIGNING_KEY_PATH` | Only if the draft key has request signing on. See `docs/revolut-signing.md`. |

If drafts are enabled but anything is wrong (missing key, bad policy, missing production flag) the server fails to start. It never silently falls back to no limits or to disabled.

Never put `REVOLUT_WRITE_API_KEY` in a client config file. Store it in the OS keychain and extend the wrapper from `docs/tools.md`:

```sh
#!/bin/sh
REVOLUT_API_KEY="$(security find-generic-password -s revolut-mcp -w)" \
REVOLUT_WRITE_API_KEY="$(security find-generic-password -s revolut-mcp-write -w)" \
REVOLUT_ENABLE_PAYMENT_DRAFTS=1 exec /path/to/revolut-mcp
```

On Linux use `secret-tool lookup service revolut-mcp-write`.

## 3. Policy file

The file must be a regular file (not a symlink), owned by you, mode `0600`, in a directory that is not group or world writable. It is read once at startup, never reloaded, and never shown to any tool.

```json
{
  "allowed_counterparties": [
    {"id": "11111111-1111-1111-1111-111111111111", "label": "Acme Ltd", "account_id": "22222222-2222-2222-2222-222222222222"}
  ],
  "allowed_source_accounts": ["33333333-3333-3333-3333-333333333333"],
  "max_per_payment": {"EUR": "500"},
  "max_per_day": {"EUR": "1000"},
  "max_open_drafts": 5,
  "max_schedule_days": 0,
  "reference_max_len": 35
}
```

Unknown fields are rejected. Fields:

- `allowed_counterparties`: required, at least one. The model can only pay these. `id` is the Revolut counterparty id, `label` is the name shown back to the model. `account_id` (optional) pins the receiver account of that counterparty. The tool has no receiver parameter, so the model never chooses the receiving account.
- `allowed_counterparties[].max_per_day`: optional extra rolling 24-hour cap for one counterparty, per currency, for example `{"EUR": "200"}`. The global caps still apply. A currency left out of this map has only the global cap. Each currency must also be in `max_per_payment`.
- `allowed_source_accounts`: required, at least one. Only these accounts can be paid from. The account must be active and in the payment currency, so a draft never causes an implicit currency conversion.
- `max_per_payment`: currency to maximum single amount (decimal string, greater than 0). A currency not listed here cannot be drafted.
- `max_per_day`: currency to cap over a rolling 24 hours. Every currency in one map must be in the other.
- `max_open_drafts`: no new draft is created while this many unsent drafts from this server are open. Default 5, range 1 to 50. A draft that shows up again after being marked gone can push the open count over this limit for as long as it stays unsent; the 24-hour caps still hold.
- `max_schedule_days`: default 0, meaning scheduling is not allowed. Up to 30. A scheduled date must be tomorrow or later and within this many days.
- `reference_max_len`: default 35, range 1 to 140. The reference is the only free text the payee sees, and is limited to ASCII letters, digits, space and `. , / # : _ -`.

**If the local database is lost** (deleted, or a different `REVOLUT_MCP_DB`), the 24-hour caps start again from zero, because Revolut's draft list carries no amounts the ledger can trust. Unsent drafts titled `revolut-mcp <id>` that the database does not know (or a second draft with the same title) still use up `max_open_drafts` slots. Send or delete them in the app to free the slots. Drafts already sent are not visible this way.

The audit log records the draft id and ledger id of each successful `draft_payment`.

## 4. Turn on approval rules in Revolut

In Revolut Business, enable payment approval rules so that sending a draft needs a second person. This is the strongest protection and covers the cases listed under "Not protected".

## 5. Review and send drafts

Each created draft appears in the Revolut Business app under payment drafts. Open it, check the recipient, amount, currency and reference yourself (do not rely on the assistant's summary), then send or delete it. Drafts you do not send do nothing. Drafts created by this server carry the title `revolut-mcp <16 hex characters>`.

## What `unknown` means

If the connection fails or the process stops during a create call, the outcome is unknown: the draft may or may not exist. The ledger keeps counting it against your limits. The create call is never retried (except on HTTP 429), so check the Revolut app before asking again. The server later matches its draft titles against `GET /payment-drafts` and resolves such rows to created, or to gone (not found, still counted in the daily cap but not in the open count). A draft that shows up later is linked again and counts as open. An identical request within 10 minutes returns the existing draft instead of creating a second one. This includes a gone draft, which is reported as `unknown`; so after you send or delete a draft in the app, the same request is not repeated until the 10 minutes have passed.

## Revoking

Delete the draft key in the Revolut Business API console, or unset `REVOLUT_ENABLE_PAYMENT_DRAFTS`. The draft tools then disappear or stop working.
