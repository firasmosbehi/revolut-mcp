# Phase 3 design: payment drafts, not payments

## Intent
Let the assistant *prepare* payments ("pay the March invoice to Acme") while a human stays the only thing that can move money. CLAUDE.md's Phase 3 says the model must never move money in one call and that confirmation happens outside the model.

## What the Revolut API gives us (read from `business.yaml`, 2026-11-25)
- `POST /payment-drafts` (scope `payment-drafts:write`) creates a draft. It stays a draft until a person **sends it for processing in the Revolut Business app**. Revolut's own approval rules can then require another approver.
- The spec has **no endpoint that sends a draft**. Only create, read, update and delete (`/payment-drafts`, `/payment-drafts/{id}`, `/payment-drafts/{id}/payments`). The draft endpoints have no `request_id`, so they are not idempotent.
- `POST /pay` (`payments:write`), `POST /transfer` and `POST /exchange` (`exchange:write`) execute immediately.

## Decision (picked by the user): Revolut drafts only
The MCP only ever creates, lists and deletes Revolut payment drafts. It never calls `/pay`, `/transfer` or `/exchange`. The human's "send" click in the Revolut app is the confirmation, outside the model, by construction.

## Goals
- `draft_payment`, `list_payment_drafts`, `delete_payment_draft`, all off by default.
- The model can never cause money to move, even if fully prompt-injected. Worst case is an unwanted draft inside human-set limits that a person deletes.
- Human-owned policy: allowlisted counterparties, per-payment and daily caps, open-draft limit.
- A separate write-capable API key; the read key keeps working for everything else.

## Non-goals
- No FX (`/exchange` executes immediately and has no draft form). Left for a later decision.
- No `confirm_*` tools and no local confirm/hash/expiry state. CLAUDE.md's tool list and "draft expiry / confirmation hash" tests are replaced by this design (needs the user's approval, see Task 8).
- No bulk drafts, no editing drafts, no webhooks.
- No code path to `/pay`, `/transfer`, `/exchange`, or to sending a draft.

## Anti-goals (would make this a failure even if it works)
- Any model-reachable way to send or approve a payment.
- Silent fallback to "no limits" when the policy file is missing or wrong.
- Duplicate drafts from a retried or repeated call.

## My calls (not discussed with the user, change if wrong)
1. **Gating, all required, else the tools are not registered:** `REVOLUT_ENABLE_PAYMENT_DRAFTS=1`, `REVOLUT_WRITE_API_KEY`, a valid policy file; production also needs `REVOLUT_ALLOW_PRODUCTION_WRITES=1`. Enabled but misconfigured is a startup error (fail closed), not silently disabled.
2. **Policy file** `<config dir>/revolut-mcp/policy.json` (`REVOLUT_MCP_POLICY`), mode 0600, edited only by the human. A currency with no cap is not allowed.
3. **Caps count conservatively:** drafts we created today (UTC) minus those we deleted. A draft whose creation outcome is unknown (timeout) counts until reconciled.
4. **Dedupe:** an identical request within 10 minutes returns the existing draft instead of creating another. No automatic retry of the POST on 5xx or timeouts (only on 429).
5. **Delete only our own drafts** (tracked in the local ledger). Human-made drafts are never deletable by the model.
6. **Server-generated draft title** (`revolut-mcp <short id>`); the model supplies only the reference text, which is length-capped and rejected if it contains control characters.
7. **Single payment per draft**, no charge-bearer or reason-code options exposed.
8. **Request signing is a gated prerequisite.** The signed-message format is not in the spec and the docs site blocks fetching, so Task 4 stops until the user supplies the exact "Message construction" text.

## Left to the builder
Package layout inside the plan's file list, SQL details, error message wording.
