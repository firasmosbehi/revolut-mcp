# Phase 3 design: payment drafts, not payments

## Intent
Let the assistant *prepare* payments ("pay the March invoice to Acme") while a human stays the only thing that can move money. CLAUDE.md's Phase 3 says the model must never move money in one call and that confirmation happens outside the model.

## What the Revolut API gives us (read from `business.yaml`, 2026-11-25)
- `POST /payment-drafts` (scope `payment-drafts:write`) creates a draft (201 with `{id}`; 204 means no payments were provided). It stays a draft until a person **sends it for processing in the Revolut Business app**. Revolut's own approval rules can then require another approver.
- The spec has **no endpoint that sends or approves a draft**. The draft endpoints are create, read, delete, and edit (`PATCH /payment-drafts/{id}`, `POST/PATCH/DELETE /payment-drafts/{id}/payments[/{payment_id}]`). **The edit endpoints also work on drafts created by a person in the Revolut Business app**, and all of them sit under the same `payment-drafts:write` scope.
- The draft endpoints have no `request_id`, so creation is not idempotent. `schedule_for` must be in the future. A payment's currency must match the recipient's currency.
- `POST /pay` (`payments:write`), `POST /transfer` and `POST /exchange` (`exchange:write`) execute immediately.

## Decision (picked by the user): Revolut drafts only
The MCP only ever creates, lists and deletes Revolut payment drafts. It never calls `/pay`, `/transfer` or `/exchange`, and never edits a draft. The human's "send" click in the Revolut app is the confirmation, outside the model, by construction.

## Goals
- `draft_payment`, `list_payment_drafts`, `delete_payment_draft`, all off by default.
- A model that is fully prompt-injected cannot make money move. Worst case is an unwanted draft inside human-set limits that a person deletes or simply doesn't send.
- Human-owned policy: allowlisted counterparties (with pinned receiver accounts), allowed source accounts, per-payment and rolling-24h caps, open-draft limit.
- A separate write-capable API key; the read key keeps working for everything else and can never write.

## Threat model (what the limits do and don't protect)
- **Protected:** a model that follows injected instructions (from merchant names, references, documents). It can only call the three tools, only inside the policy, and a human must still send.
- **Not protected:** anything running as the same OS user with a shell or file access (for example a coding agent allowed to run the keychain command or edit `policy.json`). That process can read the write key and could use the app-draft edit endpoints to change a draft the human created. Mitigations: run this server only in clients without shell access, scope the key to `payment-drafts:*` only, and turn on Revolut's payment approval rules so a second person approves. The setup guide must say this plainly.

## Non-goals
- No FX. `/exchange` executes immediately and has no draft form. A draft in a currency different from the source account is refused, so no implicit conversion happens either.
- No `confirm_*` tools and no local confirm/hash/expiry state. CLAUDE.md's tool list, rule 2 wording and its "draft expiry / confirmation hash" tests are replaced by this design (needs the user's approval, Task 1 Step 0).
- No bulk drafts, no editing drafts, no card receivers, no webhooks.
- No code path to `/pay`, `/transfer`, `/exchange`, to any draft edit endpoint, or to sending a draft.

## Anti-goals (would make this a failure even if it works)
- Any model-reachable way to send or approve a payment, or to edit a human-made draft.
- Silent fallback to "no limits" or to a default when the policy is missing, loose or ambiguous.
- Duplicate or lost drafts from a retried, cancelled or crashed call.

## My calls (not discussed with the user, change if wrong)
1. **Gating, all required, else the tools are not registered:** `REVOLUT_ENABLE_PAYMENT_DRAFTS=1`, `REVOLUT_WRITE_API_KEY` (different from the read key), a valid policy file; production also needs `REVOLUT_ALLOW_PRODUCTION_WRITES=1`. Flag values other than empty, `0` or `1` are errors. Enabled but misconfigured is a startup error (fail closed).
2. **Policy file** `<config dir>/revolut-mcp/policy.json` (`REVOLUT_MCP_POLICY`), regular file owned by the current user, mode 0600, parent directory not group/world writable. Read once at startup, never reloaded, never exposed to any tool. A currency with no cap is not allowed; `allowed_source_accounts` is required.
3. **The model never chooses the receiver account.** The policy pins an optional `account_id` per allowlisted counterparty; the tool has no receiver parameter.
4. **Reference text** is restricted to ASCII `[A-Za-z0-9 .,/#:_-]`, 35 characters by default (policy can raise to at most 140). It is the only free text the payee sees, so it is a spoofing and exfiltration channel.
5. **Scheduling is off by default** (`max_schedule_days` 0). When enabled, a scheduled date must be tomorrow or later and within the limit.
6. **Caps use a rolling 24 hours** of reserved, created, unknown and gone drafts (no UTC-midnight doubling). Failed and deleted drafts free their budget.
7. **Crash and cancel safety.** The draft title is `revolut-mcp <16-hex ledger id>`, so the ledger can find its own drafts later. The create call and its ledger updates run detached from the request context. At startup any row still `reserved` becomes `unknown`. Unknown rows are resolved by matching titles in `GET /payment-drafts?source=api`: a match records the Revolut id; absence moves the row to `gone` (counts toward the daily cap, not the open count). Resolution runs before every new reservation and on list.
8. **Dedupe:** an identical request within 10 minutes returns the existing draft instead of creating another. The create call is never retried except on HTTP 429.
9. **Delete only our own drafts** (ledger status `created`, matched by Revolut id). Human-made drafts are never deletable or editable by the model.
10. **Only the write client can write**, and only `POST /payment-drafts` and `DELETE /payment-drafts/{id}`; the read client refuses every non-GET; redirects are never followed.
11. **Source account must be active and in the payment currency**, so a draft can't cause an implicit conversion.
12. **Request signing** is required only if the API key has signing enabled. Its message format is not in the spec, so it is a gated task that stops until the user supplies the exact text.

## Deferred (not in the plan)
FX; editing drafts.

Added 2026-11-26: optional per-counterparty daily caps; unsent remote `revolut-mcp` drafts missing from the ledger use open-draft slots (the 24h caps still reset if the database is lost); the audit line records the draft and ledger ids. A late-listed draft marked `failed` or `gone` is linked again.

## Left to the builder
Package layout inside the plan's file list, SQL details, error wording.
