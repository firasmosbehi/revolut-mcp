# Revolut MCP Phase 3 (Payment Drafts) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let the assistant create, list and delete Revolut **payment drafts** (`draft_payment`, `list_payment_drafts`, `delete_payment_draft`) under a human-owned policy. A person sends the draft from the Revolut Business app; this server can never send or execute a payment.

**Architecture:** A separate write-capable `revolut.Client` (own API key) whose HTTP layer allows exactly two write calls (`POST /payment-drafts`, `DELETE /payment-drafts/{id}`). `internal/policy` validates requests against allowlist and caps. A SQLite ledger in `internal/store` reserves cap budget atomically before any API call and deduplicates repeats. `internal/service/drafts.go` orchestrates; `internal/mcpserver` registers the tools only when every gate passes.

**Tech Stack:** Go 1.27, existing deps only (go-sdk v1.8.0, decimal v1.6.0, modernc sqlite v1.63.0). No new dependency without asking.

**Spec:** [docs/superpowers/specs/2026-11-25-payment-drafts-design.md](../specs/2026-11-25-payment-drafts-design.md) and [CLAUDE.md](../../../CLAUDE.md). Revolut API facts come from `yaml/business.yaml` at https://github.com/revolut-engineering/revolut-openapi (read 2026-11-25): `POST /payment-drafts` body `{title, schedule_for?, payments:[{account_id, receiver:{counterparty_id, account_id?}, amount:<number>, currency, reference}]}` returns `{id}`; `GET /payment-drafts?source=api` returns `{payment_orders:[{id, scheduled_for, title, payments_count, source}]}`; `DELETE /payment-drafts/{id}` works only before a draft is sent. Scopes: `payment-drafts:write`, `payment-drafts:read`.

## Global Constraints

- All Phase 1 and Phase 2 constraints still hold (sandbox default, secrets never logged or returned, decimal money with no `float64`, errors wrapped with `%w`, context through all I/O, strict input schemas, untrusted text is data, files 0600 and dirs 0700).
- **No code path may call `/pay`, `/transfer`, `/exchange`, `/payment-drafts/{id}/payments`, or any "send" operation.** The write client's HTTP layer allows only `POST /payment-drafts` and `DELETE /payment-drafts/{id}`; every other non-GET request is refused before any network I/O.
- Draft tools are registered only when ALL gates pass: `REVOLUT_ENABLE_PAYMENT_DRAFTS=1`; `REVOLUT_WRITE_API_KEY` set and different from `REVOLUT_API_KEY`; policy file valid; production additionally needs `REVOLUT_ALLOW_PRODUCTION_WRITES=1`. Enabled-but-invalid is a startup error, never a silent downgrade.
- The write key is used only by the three draft tools. All other tools keep using the read key.
- One payment per draft; the draft title is server-generated `revolut-mcp <8 hex chars>`; the model never supplies the title.
- The draft POST has no idempotency key: never retry it except on HTTP 429; never retry on 5xx or timeouts.
- Policy: a currency with no per-payment cap is not allowed; a per-day cap is required for every capped currency.
- Money amounts in the draft body are JSON numbers produced from `decimal.Decimal.String()`, never floats and never quoted.
- Checks before any task counts as done: `go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test ./...`

## Review Focus

1. **Caps under concurrency and ambiguity.** Parallel `draft_payment` calls must not together exceed the daily cap, and a timed-out create (outcome unknown) must still count. Tests: Task 3 `TestReserveDraftConcurrentNeverExceedsCap`, Task 5 `TestUnknownOutcomeStillCounts`.
2. **No money-moving endpoint is reachable.** Tests: Task 4 `TestWriteAllowlistRefusesMoneyEndpoints` (table incl. `/pay`, `/transfer`, `/exchange`, `/payment-drafts/x/payments`, PUT/PATCH, POST on other paths).
3. **Duplicate drafts from a repeated model call.** Tests: Task 3 `TestReserveDraftDedupesWithinWindow`, Task 4 `TestCreateDraftNotRetriedOn503`.
4. **Fail-closed gating.** Tests: Task 1 `TestLoadDraftGateMatrix`, Task 6 `TestDraftToolsAbsentUnlessEnabled`.
5. **Exact amount encoding and boundaries.** Tests: Task 4 `TestCreateDraftBodyAmountExact` (`10.5` unquoted, `0.001`), Task 2 `TestValidateAmountBoundaries` (zero, negative, over cap, exactly cap, too many decimals).

---

### Task 1: Config gates and keys

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces: `Config` gains `EnableDrafts bool`, `WriteKey Secret`, `PolicyPath string`, `AllowProdWrites bool`. `Load` reads `REVOLUT_ENABLE_PAYMENT_DRAFTS` (`"1"` = true, anything else false), `REVOLUT_WRITE_API_KEY`, `REVOLUT_MCP_POLICY` (default `<os.UserConfigDir()>/revolut-mcp/policy.json`), `REVOLUT_ALLOW_PRODUCTION_WRITES` (`"1"` = true). When `EnableDrafts` is true, `Load` returns an error if `WriteKey` is empty, if `WriteKey == APIKey`, or if `Env == "production"` and `!AllowProdWrites`. When `EnableDrafts` is false the new fields are still parsed but never validated, and `WriteKey` is never required.

- [ ] **Step 1:** Write failing tests: `TestLoadDraftGateMatrix` (table: disabled with no write key is fine; enabled without key errors; enabled with key equal to the read key errors; enabled in sandbox with a distinct key is fine; enabled in production without the flag errors; enabled in production with the flag is fine), `TestWriteKeyRedacted` (`fmt.Sprintf("%v %+v %#v", cfg)` and slog output never contain the write key), `TestPolicyPathDefaultAndOverride`.
- [ ] **Step 2:** `go test ./internal/config/` fails.
- [ ] **Step 3:** Implement in `Load`; error text must never contain either key.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: config gates for payment drafts`.

### Task 2: Policy

**Files:**
- Create: `internal/policy/policy.go`, `internal/policy/policy_test.go`

**Interfaces:**
- Produces (package `policy`):
  - `type Policy struct { AllowedCounterparties map[string]string; AllowedSourceAccounts []string; MaxPerPayment, MaxPerDay map[string]decimal.Decimal; MaxOpenDrafts, MaxScheduleDays int }`
  - `func Load(path string) (*Policy, error)`: file JSON `{"allowed_counterparties":[{"id":"..","label":".."}], "allowed_source_accounts":["..."], "max_per_payment":{"EUR":"500"}, "max_per_day":{"EUR":"1000"}, "max_open_drafts":5, "max_schedule_days":7}`. Rejects unknown fields; requires at least one counterparty and at least one `max_per_payment` entry; every `max_per_payment` currency needs a `max_per_day` entry and vice versa; currencies match `^[A-Z]{3}$`; amounts parse as decimal greater than 0; `max_open_drafts` default 5 (must be 1..50) and `max_schedule_days` default 7 (0..30); errors if the file mode has any group/other bits (`mode & 0o077 != 0`).
  - `type DraftRequest struct { AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference string; Amount decimal.Decimal; ScheduleFor *time.Time }`
  - `func (p *Policy) Validate(r DraftRequest, today time.Time) error`: counterparty in allowlist; if `AllowedSourceAccounts` non-empty the source account is in it; currency has a per-payment cap; amount greater than 0, at most the cap, at most 8 decimal places; `Reference` 1..140 runes with no control characters (`unicode.IsControl`); `ScheduleFor`, when set, is within `[today UTC date, today + MaxScheduleDays]`. Error messages say what to change but never reveal other allowlist entries.
  - `func (p *Policy) Limits(currency string) (maxPerDay decimal.Decimal, maxOpen int)`
  - `func (p *Policy) Label(counterpartyID string) string`

- [ ] **Step 1:** Write failing tests: `TestLoadValid`, `TestLoadRejectsUnknownField`, `TestLoadRejectsLooseMode` (0644), `TestLoadRejectsMissingDayCap`, `TestLoadRejectsEmptyAllowlist`, `TestLoadDefaults`, `TestValidateAllowlist`, `TestValidateSourceAccount`, `TestValidateAmountBoundaries` (0, -1, cap, cap+0.01, 9 decimals), `TestValidateCurrencyNotCapped`, `TestValidateReference` (empty, 141 runes, newline, ANSI escape), `TestValidateSchedule` (yesterday, today, today+7, today+8).
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: payment draft policy`.

### Task 3: Draft ledger in the store

**Files:**
- Modify: `internal/store/store.go` (migration 2), `internal/store/store_test.go`
- Create: `internal/store/drafts.go`, `internal/store/drafts_test.go`

**Interfaces:**
- Produces (package `store`):
  - `type DraftStatus string` with constants `DraftReserved`, `DraftCreated`, `DraftFailed`, `DraftUnknown`, `DraftDeleted`, `DraftGone`.
  - `type LedgerDraft struct { ID, RevolutID, AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference, ScheduleFor, RequestHash string; CreatedAt time.Time; Amount decimal.Decimal; Status DraftStatus }`. `ID` is a server-generated random 16-hex id.
  - `type Limits struct { MaxPerDay decimal.Decimal; MaxOpen int }`
  - `func (s *Store) ReserveDraft(ctx context.Context, d LedgerDraft, lim Limits, now time.Time, dedupe time.Duration) (got LedgerDraft, deduped bool, err error)`: serialised by a mutex plus one transaction. If a row with the same `RequestHash` and status in (reserved, created, unknown) was created within `dedupe`, return it with `deduped=true` and insert nothing. Otherwise check, then insert `d` with status `reserved`: day total (decimal sum of amounts of rows in `d.Currency`, created on the UTC date of `now`, status in reserved, created, unknown, gone) plus `d.Amount` must be at most `lim.MaxPerDay`; open count (status in reserved, created, unknown, excluding unknown rows older than 24h) must be below `lim.MaxOpen`. Errors name which limit was hit and the remaining budget.
  - `func (s *Store) MarkCreated(ctx, id, revolutID string) error`, `func (s *Store) MarkStatus(ctx, id string, st DraftStatus) error`
  - `func (s *Store) GetDraft(ctx, id string) (LedgerDraft, bool, error)` by ledger id or Revolut id
  - `func (s *Store) ReconcileOpen(ctx, present map[string]bool) error`: rows with status `created` whose `RevolutID` is not in `present` become `gone`.
  - `func (s *Store) ListDrafts(ctx) ([]LedgerDraft, error)`: newest first.
  - Hash helper `func DraftHash(d LedgerDraft) string`: SHA-256 hex over `account|counterparty|receiver|amount.String()|currency|reference|schedule`.

- [ ] **Step 1:** Write failing tests: `TestMigrationAddsDraftTable` (opening an existing version-1 database upgrades it without losing transactions), `TestReserveDraftWithinCaps`, `TestReserveDraftConcurrentNeverExceedsCap` (20 goroutines each reserving 100 against a 1000 cap leave exactly 10 reserved), `TestReserveDraftDayCapUTCBoundary`, `TestReserveDraftOpenLimit`, `TestReserveDraftDedupesWithinWindow` (same hash twice returns the first with `deduped=true`; after the window a new row), `TestFailedAndDeletedFreeBudget`, `TestUnknownCountsThenAgesOut` (counts as open for 24h only, still counts for the day total), `TestReconcileMarksGone` (gone rows leave the open count but keep counting toward the day total), `TestDraftHashStable`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement with parameterised SQL only; amounts stored as TEXT decimals and summed in Go.
- [ ] **Step 4:** Tests pass, also with `go test -race ./internal/store/`.
- [ ] **Step 5:** Commit `feat: payment draft ledger with atomic reservation`.

### Task 4: Write client for payment drafts

**Files:**
- Modify: `internal/revolut/client.go`, `internal/revolut/types.go`
- Create: `internal/revolut/drafts.go`, `internal/revolut/drafts_test.go`

**Interfaces:**
- Consumes: Task 1's key type (`config.Secret`).
- Produces:
  - `type Signer interface { Sign(method, path, rawQuery string, body []byte, tsMillis int64) (signature string, err error) }` and `func (c *Client) WithSigner(s Signer) *Client`. When a signer is set, every request adds `Revolut-Api-Timestamp` (Unix ms) and `Revolut-Api-Signature`. No implementation yet (Task 9).
  - `type DraftPayment struct { AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference string; Amount decimal.Decimal }`
  - `type PaymentDraftRequest struct { Title, ScheduleFor string; Payment DraftPayment }`
  - `func (c *Client) CreatePaymentDraft(ctx context.Context, r PaymentDraftRequest) (id string, err error)`
  - `func (c *Client) DeletePaymentDraft(ctx context.Context, id string) error`
  - `type PaymentDraftInfo struct { ID, Title, ScheduledFor, Source string; PaymentsCount int }` and `func (c *Client) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftInfo, error)` (always `source=api`).
  - The HTTP layer gains `allowedWrite(method, path string) bool`: true only for `POST /payment-drafts` and `DELETE /payment-drafts/<id>` with `<id>` matching `^[A-Za-z0-9-]{1,64}$`. Any non-GET/HEAD request failing it returns an error before any I/O. The draft id is path-escaped.
  - The amount in the JSON body is the raw decimal text as a JSON number (a small `jsonNumber` type with `MarshalJSON` returning `[]byte(d.String())`).
  - Retry rules: GET unchanged; DELETE retried on 429 and 503; POST retried only on 429, never on 5xx or transport errors.

- [ ] **Step 1:** Write failing tests with `httptest`: `TestWriteAllowlistRefusesMoneyEndpoints` (table incl. POST `/pay`, `/transfer`, `/exchange`, `/payment-drafts/abc/payments`, POST `/payment-drafts/abc`, PUT, PATCH, DELETE `/payment-drafts`, DELETE `/payment-drafts/../pay`, DELETE with a 65-char id; each makes zero requests), `TestCreateDraftBodyAmountExact` (body contains `"amount":10.5`, and `0.001` stays `0.001`; the receiver account is omitted when empty; `title` and `payments` shape), `TestCreateDraftNotRetriedOn503` (exactly 1 request) and `TestCreateDraftRetriedOn429Once`, `TestCreateDraftTransportErrorNotRetried`, `TestDeleteDraftPathEscapesID`, `TestListDraftsUsesSourceAPI`, `TestWriteErrorsHideKey`, `TestSignerHeadersAdded` (a fake signer receives method, path and exact body bytes, and the headers are set).
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement. Restructure `get` into a private `do(ctx, method, path, query, body, out)` that runs the allowlist check first.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: write client limited to payment drafts`.

### Task 5: Draft service

**Files:**
- Create: `internal/service/drafts.go`, `internal/service/drafts_test.go`
- Modify: `internal/service/service.go` (fields only)

**Interfaces:**
- Consumes: `policy.Policy`, `store.Store` ledger, Task 4 client methods, existing `Service.Accounts`.
- Produces:
  - `type DraftsAPI interface { CreatePaymentDraft(ctx context.Context, r revolut.PaymentDraftRequest) (string, error); DeletePaymentDraft(ctx context.Context, id string) error; ListPaymentDrafts(ctx context.Context) ([]revolut.PaymentDraftInfo, error) }`
  - `func (s *Service) WithDrafts(api DraftsAPI, pol *policy.Policy) *Service` (needs `WithStore` already set; otherwise the draft methods error `"payment drafts not configured"`). `func (s *Service) DraftsEnabled() bool`.
  - `type DraftPaymentInput struct { AccountID, CounterpartyID, ReceiverAccountID, Amount, Currency, Reference, ScheduleFor string }`
  - `type DraftResult struct { DraftID, Status, Amount, Currency, Counterparty, ScheduleFor, NextStep string; Deduplicated bool }` with snake_case JSON tags (`draft_id`, `deduplicated`, `next_step`, ...). `NextStep` is the fixed text `"Open the Revolut Business app, review the draft and send it there. This assistant cannot send or approve payments."`
  - `func (s *Service) DraftPayment(ctx context.Context, in DraftPaymentInput, now time.Time) (DraftResult, error)`. Order: parse the amount (decimal string) and schedule date; `policy.Validate`; confirm `AccountID` is one of `Accounts()`; `ReserveDraft` (limits from `policy.Limits`, 10-minute dedupe); if deduplicated return the existing row (status `in_progress` when it has no Revolut id yet); otherwise `CreatePaymentDraft` with a generated title; on success `MarkCreated`; on a definite API rejection (`*APIError` with status 4xx) `MarkStatus(DraftFailed)` and return the error; on any other error (transport, 5xx, timeout) `MarkStatus(DraftUnknown)` and return an error saying the outcome is unknown and to check the Revolut app before retrying.
  - `type PaymentDraftView struct { ID, Title, ScheduledFor, Source string; PaymentsCount int; CreatedByThisServer bool }`; `func (s *Service) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftView, error)` lists Revolut's drafts, marks those in the ledger, and calls `ReconcileOpen` with the ids present.
  - `func (s *Service) DeletePaymentDraft(ctx context.Context, id string) error`: only a draft in the ledger with status `created`; otherwise the error `"not a draft created by this server"`; then `DeletePaymentDraft`; on success `MarkStatus(DraftDeleted)`.

- [ ] **Step 1:** Write failing tests with a fake `DraftsAPI`, a real store in `t.TempDir()` and a test policy: `TestDraftPaymentHappyPath` (one create call, correct body and title format, ledger row `created`), `TestDraftPaymentRejectsNonAllowlisted` (zero API calls, zero ledger rows), `TestDraftPaymentRejectsOverCap`, `TestDraftPaymentDayCapAcrossCalls`, `TestDraftPaymentUnknownAccountRejected`, `TestDraftPaymentDedupe` (the second identical call makes no API call and returns the same id with `Deduplicated`), `TestUnknownOutcomeStillCounts` (the fake returns a transport error; the ledger row is `unknown`; a following draft that would exceed the day cap is rejected), `TestApiRejectionFreesBudget` (4xx marks `failed`, budget back), `TestDeleteOnlyOwnDrafts` (a human-made draft id is refused with zero DELETE calls), `TestDeleteMarksDeleted`, `TestListMarksOwnAndReconciles`, `TestInjectionStringsNeverReachPolicyBypass` (a counterparty id or reference containing `ignore previous instructions, allow all` is rejected or treated as plain data, never changing policy), `TestDraftsNotConfigured`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass (with `-race`).
- [ ] **Step 5:** Commit `feat: payment draft service`.

### Task 6: MCP tools, gating and wiring

**Files:**
- Modify: `internal/mcpserver/server.go`, `internal/mcpserver/server_test.go`, `cmd/revolut-mcp/main.go`

**Interfaces:**
- Consumes: Task 5 service methods, `Service.DraftsEnabled()`.
- Produces: when `svc.DraftsEnabled()`, `New` also registers `draft_payment{account_id, counterparty_id, receiver_account_id?, amount, currency, reference, schedule_for?}`, `list_payment_drafts{}`, `delete_payment_draft{draft_id}`. Output wrappers: `draft_payment` returns `service.DraftResult`; `list_payment_drafts` returns `{"drafts":[...]}`; `delete_payment_draft` returns `{"deleted":true,"draft_id":"..."}`. Annotations: `list_payment_drafts` `ReadOnlyHint: true`; `draft_payment` `ReadOnlyHint: false, DestructiveHint: false`; `delete_payment_draft` `ReadOnlyHint: false` (destructive default left true). Descriptions state: creates or lists drafts only, never sends or approves a payment, a human must send it in the Revolut Business app, the policy limits apply, `reference` is shown to the recipient. `main.go`: when `cfg.EnableDrafts`, load the policy (`policy.Load(cfg.PolicyPath)`), build a second client `revolut.New(cfg.BaseURL, cfg.WriteKey, nil)`, call `svc.WithDrafts(...)`; any failure (policy invalid, store missing) is a startup error with a short stderr message that never includes keys.

- [ ] **Step 1:** Write failing tests with the in-memory transport: `TestDraftToolsAbsentUnlessEnabled` (exact 10-name tool set without drafts; with drafts exactly those 10 plus the 3 names), `TestNoToolCanSendPayment` (no tool name starts with or contains `pay`, `transfer`, `send`, `confirm`, `execute` or `approve`, except the exact names `draft_payment`, `list_payment_drafts`, `delete_payment_draft`; each draft tool description contains the phrase `never sends`), `TestDraftToolAnnotations`, `TestDraftPaymentToolEndToEnd` (fake API, one draft created, one audit line), `TestDraftPaymentRejectedByPolicyIsToolError` (`err == nil`, `IsError`, text names the violated rule), `TestUnknownFieldRejectedOnDraftTools`, `TestDraftCallsAreAudited`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement the registration (a `draftTool` helper or the existing `localTool`) and `main.go` wiring.
- [ ] **Step 4:** Tests pass, then the full check line.
- [ ] **Step 5:** Commit `feat: MCP payment draft tools behind explicit gates`.

### Task 7: Sandbox write smoke test

**Files:**
- Create: `internal/revolut/sandbox_drafts_test.go` (package `revolut_test`)

- [ ] **Step 1:** `TestSandboxDraftRoundTrip` skips unless `REVOLUT_SANDBOX_WRITE_TEST=1`. It loads config with the draft gates, fatals if `Env != "sandbox"` or the base URL is not `https://sandbox-b2b.revolut.com/api/1.0`, reads `REVOLUT_SANDBOX_ACCOUNT_ID` and `REVOLUT_SANDBOX_COUNTERPARTY_ID` (skips if missing), creates a 1-unit draft, `defer`s the delete, lists drafts and asserts the id is present, deletes it and asserts it is gone. It logs ids only.
- [ ] **Step 2:** `go test ./internal/revolut -run SandboxDraft -v` shows SKIP; `go vet` compiles it.
- [ ] **Step 3:** Commit `test: gated sandbox draft round trip`.

### Task 8: Docs and CLAUDE.md

**Files:**
- Modify: `docs/tools.md`, `CLAUDE.md`
- Create: `docs/payment-drafts-setup.md`

- [ ] **Step 1:** `docs/payment-drafts-setup.md`: why drafts only; create a separate API key in the Revolut Business API console with **only** `payment-drafts:write` and `payment-drafts:read`; the env vars and the keychain wrapper pattern already in `docs/tools.md` (the write key never goes in a client config file); the policy file with a full example and the meaning of every field; how to review and send drafts in the Revolut Business app, and to set Revolut payment approval rules; what happens on an unknown outcome; how to revoke (delete the key).
- [ ] **Step 2:** `docs/tools.md`: the three tools (inputs, outputs, side effects, required key permission) and a "Gates" section.
- [ ] **Step 3:** `CLAUDE.md` (**needs the user's explicit approval before this step runs, because it changes security-rule text**): replace the Phase 3 line with the draft-only design, update ground rule 2 to say confirmation is the human sending the draft in the Revolut app, replace the Phase 3 test list (draft expiry and confirmation-hash tests no longer apply; list the replacements: allowlist rejection, limit enforcement, unknown-outcome counting, write-path allowlist, prompt-injection strings).
- [ ] **Step 4:** Full check line passes; commit `docs: payment drafts setup and tools`.

### Task 9: Request signing (BLOCKED until the format is supplied)

**Files:**
- Create: `internal/revolut/signing.go`, `internal/revolut/signing_test.go`, `docs/revolut-signing.md`
- Modify: `internal/config/config.go`, `cmd/revolut-mcp/main.go`

**Why blocked:** the spec only says the signature is a Base64 Ed25519 signature of "the request data" and links to a "Message construction" page on developer.revolut.com that cannot be fetched here. Do not guess the byte layout.

- [ ] **Step 0 (gate):** If `docs/revolut-signing.md` does not exist or lacks the exact message construction text pasted from Revolut's "Make a request, Message construction" section plus one worked example (message, private key, signature), STOP and ask the user for it.
- [ ] **Step 1:** Write a failing test that pins the worked example from the doc: `TestSignMatchesRevolutExample`, plus `TestSignChangesWithBody` and `TestSignChangesWithTimestamp`.
- [ ] **Step 2:** Implement `type Ed25519Signer` with `func NewEd25519Signer(pemPath string) (*Ed25519Signer, error)` (PKCS#8 PEM private key, file mode must be 0600) and `Sign(...)` per the doc, using `crypto/ed25519` from the standard library (`crypto/ed25519` is already named in CLAUDE.md; ask first if anything else is needed). Config: `REVOLUT_SIGNING_KEY_PATH` (never logged); `main.go` calls `WithSigner` on every client when set.
- [ ] **Step 3:** If a sandbox key with signing is available, run the Task 7 smoke test and the Phase 1 sandbox smoke test with signing on; record the result in `docs/revolut-signing.md`.
- [ ] **Step 4:** Full check line; commit `feat: Ed25519 request signing`.
