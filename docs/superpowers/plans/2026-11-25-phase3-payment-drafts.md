# Revolut MCP Phase 3 (Payment Drafts) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let the assistant create, list and delete Revolut **payment drafts** (`draft_payment`, `list_payment_drafts`, `delete_payment_draft`) under a human-owned policy. A person sends the draft from the Revolut Business app; this server can never send, approve, edit or execute a payment.

**Architecture:** A separate `revolut.DraftWriter` (own API key) is the only type whose HTTP layer allows writes, and only `POST /payment-drafts` and `DELETE /payment-drafts/{id}`. `internal/policy` validates requests. A SQLite ledger in `internal/store` reserves cap budget atomically before any API call, deduplicates repeats and survives crashes. `internal/service/drafts.go` orchestrates; `internal/mcpserver` registers the tools only when every gate passes.

**Tech Stack:** Go 1.27, existing deps only (go-sdk v1.8.0, decimal v1.6.0, modernc sqlite v1.63.0). No new dependency without asking.

**Spec:** [docs/superpowers/specs/2026-11-25-payment-drafts-design.md](../specs/2026-11-25-payment-drafts-design.md) and [CLAUDE.md](../../../CLAUDE.md). Revolut API facts come from `yaml/business.yaml` at https://github.com/revolut-engineering/revolut-openapi (read 2026-11-25): `POST /payment-drafts` body `{title, schedule_for?, payments:[{account_id, receiver:{counterparty_id, account_id?}, amount:<number>, currency, reference}]}` returns 201 `{id}` (204 = no payments, a failure for us); `GET /payment-drafts?source=api` returns `{payment_orders:[{id, scheduled_for, title, payments_count, source}]}` (unsent drafts only, no pagination); `GET /payment-drafts/{id}`; `DELETE /payment-drafts/{id}` returns 204 and works only before a draft is sent. The create response `id` is typed `string/number`, the others `uuid`: treat ids as opaque strings matching `^[A-Za-z0-9-]{1,64}$`. Scopes `payment-drafts:write` and `payment-drafts:read`. The same write scope also allows editing drafts made by people in the app (`PATCH /payment-drafts/{id}`, `/payments` endpoints): this server must never call them.

## Global Constraints

- All Phase 1 and Phase 2 constraints still hold (sandbox default, secrets never logged or returned, decimal money with no `float64`, errors wrapped with `%w`, context through all I/O, strict input schemas, untrusted text is data, files 0600 and dirs 0700).
- **No code path may call `/pay`, `/transfer`, `/exchange`, any draft edit endpoint (`PATCH`, `/payment-drafts/{id}/payments...`), or any "send" operation.** `revolut.New` (the read client) refuses every non-GET before any I/O. Only `revolut.NewDraftWriter` allows `POST /payment-drafts` and `DELETE /payment-drafts/<id>`. The write client never follows redirects.
- Draft tools are registered only when ALL gates pass: `REVOLUT_ENABLE_PAYMENT_DRAFTS=1`; `REVOLUT_WRITE_API_KEY` set and different from `REVOLUT_API_KEY`; policy file valid; production additionally needs `REVOLUT_ALLOW_PRODUCTION_WRITES=1`. Enabled-but-invalid is a startup error, never a silent downgrade. Gate flag values other than empty, `0` or `1` are errors.
- The write key is used only by the `DraftWriter`, which only the three draft tools use.
- One payment per draft; the draft title is `revolut-mcp <16-hex ledger id>`; the model never supplies the title or the receiver account.
- The draft POST has no idempotency key: never retry it except on HTTP 429.
- Policy: a currency with no per-payment cap is not allowed; every capped currency needs a per-day cap; `allowed_source_accounts` is required and non-empty.
- Draft request amounts are JSON numbers produced from `decimal.Decimal.String()`, never floats and never quoted.
- Caps use a rolling 24 hours, not a UTC day.
- Checks before any task counts as done: `go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test ./...`

## Review Focus

1. **Caps under concurrency, ambiguity and cancellation.** Parallel `draft_payment` calls and two processes on one database must not together exceed a cap; a cancelled or timed-out create must still be recorded and counted. Tests: Task 3 `TestReserveDraftConcurrentNeverExceedsCap`, `TestReserveDraftTwoStoresSameFile`, `TestStartupReservedBecomesUnknown`; Task 5 `TestCancelledCreateStillRecorded`, `TestUnknownOutcomeStillCounts`, `TestUnknownResolvedByTitle`.
2. **No money-moving or draft-editing endpoint is reachable, and the read client cannot write.** Tests: Task 4 `TestWriteAllowlistRefusesMoneyEndpoints`, `TestReadClientRefusesWrites`, `TestWriteClientDoesNotFollowRedirect`.
3. **Duplicate drafts from a repeated model call.** Tests: Task 3 `TestReserveDraftDedupesWithinWindow`, Task 4 `TestCreateDraftNotRetriedOn503`.
4. **Fail-closed gating and policy loading.** Tests: Task 1 `TestLoadDraftGateMatrix`, Task 2 `TestLoadRejectsSymlinkOtherOwnerLooseParent`, Task 6 `TestDraftToolsAbsentUnlessEnabled`.
5. **Exact amount encoding, payee-visible text and implicit FX.** Tests: Task 4 `TestCreateDraftBodyAmountExact`, Task 2 `TestValidateAmountBoundaries`, `TestValidateReference` (bidi, zero-width, Cyrillic homoglyphs), Task 5 `TestDraftPaymentRejectsCrossCurrencySource`.

---

### Task 1: Config gates and keys

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces: `Config` gains `EnableDrafts bool`, `WriteKey Secret`, `PolicyPath string`, `AllowProdWrites bool`. `Load` reads `REVOLUT_ENABLE_PAYMENT_DRAFTS`, `REVOLUT_ALLOW_PRODUCTION_WRITES` (each: `""` or `"0"` = false, `"1"` = true, anything else is an error), `REVOLUT_WRITE_API_KEY`, `REVOLUT_MCP_POLICY` (default `<os.UserConfigDir()>/revolut-mcp/policy.json`). When `EnableDrafts` is true, `Load` also errors if `WriteKey` is empty, if `WriteKey == APIKey`, or if `Env == "production"` and `!AllowProdWrites`. When false, the write key is never required.

- [ ] **Step 0 (approval gate):** Before any code in this plan, the user must have approved the design note and the CLAUDE.md wording changes listed in Task 8 Step 3, because they change ground rule 2 and other security text (CLAUDE.md says to ask first). If that approval is not in the conversation, STOP and ask.
- [ ] **Step 1:** Write failing tests: `TestLoadDraftGateMatrix` (table: disabled with no write key fine; enabled without key errors; enabled with write key equal to read key errors; enabled in sandbox with a distinct key fine; enabled in production without the flag errors; with the flag fine; `REVOLUT_ENABLE_PAYMENT_DRAFTS=true` or `yes` errors), `TestWriteKeyRedacted` (`fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg)` and slog output never contain the write key), `TestPolicyPathDefaultAndOverride`.
- [ ] **Step 2:** `go test ./internal/config/` fails.
- [ ] **Step 3:** Implement in `Load`; error text must never contain either key.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: config gates for payment drafts`.

### Task 2: Policy

**Files:**
- Create: `internal/policy/policy.go`, `internal/policy/policy_test.go`

**Interfaces:**
- Produces (package `policy`):
  - `type Counterparty struct { Label, AccountID string }`; `type Policy struct { AllowedCounterparties map[string]Counterparty; AllowedSourceAccounts []string; MaxPerPayment, MaxPerDay map[string]decimal.Decimal; MaxOpenDrafts, MaxScheduleDays, ReferenceMaxLen int }`
  - `func Load(path string) (*Policy, error)`. File JSON: `{"allowed_counterparties":[{"id":"..","label":"..","account_id":"(optional)"}], "allowed_source_accounts":["..."], "max_per_payment":{"EUR":"500"}, "max_per_day":{"EUR":"1000"}, "max_open_drafts":5, "max_schedule_days":0, "reference_max_len":35}`. Rejects unknown fields; requires at least one counterparty and at least one source account; every `max_per_payment` currency needs a `max_per_day` entry and vice versa; currencies match `^[A-Z]{3}$`; amounts parse as decimals greater than 0; `max_open_drafts` default 5 (1..50); `max_schedule_days` decoded as `*int`, absent means 0, range 0..30, 0 means scheduling is not allowed; `reference_max_len` default 35, range 1..140. File checks: `os.Open` then `f.Stat()` on the open file; must be a regular file, owned by `os.Getuid()`, with no group/other permission bits; the parent directory must not be group- or world-writable. No symlink following surprises: reject if `os.Lstat` reports a symlink. The policy is read once and never reloaded.
  - `type DraftRequest struct { AccountID, CounterpartyID, Currency, Reference string; Amount decimal.Decimal; ScheduleFor *time.Time }`
  - `func (p *Policy) Validate(r DraftRequest, today time.Time) error`: counterparty in allowlist; source account in `AllowedSourceAccounts`; currency has a per-payment cap; amount greater than 0, at most the cap, at most 8 decimal places; `Reference` matches `^[A-Za-z0-9 .,/#:_-]+$`, 1..`ReferenceMaxLen` runes; `ScheduleFor`, when set, must be at least the day after `today` (UTC date) and at most `today + MaxScheduleDays` (with `MaxScheduleDays == 0` any schedule is rejected). Errors say what to change but never reveal other allowlist entries.
  - `func (p *Policy) Limits(currency string) (maxPerDay decimal.Decimal, maxOpen int)`, `func (p *Policy) Label(counterpartyID string) string`, `func (p *Policy) ReceiverAccount(counterpartyID string) string`

- [ ] **Step 1:** Write failing tests: `TestLoadValid`, `TestLoadRejectsUnknownField`, `TestLoadRejectsLooseMode` (0644), `TestLoadRejectsSymlinkOtherOwnerLooseParent` (symlink, group-writable parent dir; the other-owner case is skipped when not root), `TestLoadRejectsMissingDayCap`, `TestLoadRejectsEmptyAllowlistOrSources`, `TestLoadDefaults` (absent `max_schedule_days` means 0; explicit 0 stays 0), `TestValidateAllowlist`, `TestValidateSourceAccount`, `TestValidateAmountBoundaries` (0, -1, cap, cap+0.01, 9 decimals), `TestValidateCurrencyNotCapped`, `TestValidateReference` (empty, 36 runes with default, newline, ANSI escape, U+202E, U+200B, Cyrillic `а` homoglyph, a value allowed at 140 when `reference_max_len` is 140), `TestValidateSchedule` (default policy rejects any schedule; with 7 days: today rejected, tomorrow ok, today+7 ok, today+8 rejected), `TestReceiverAccountPinned`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: payment draft policy`.

### Task 3: Draft ledger in the store

**Files:**
- Modify: `internal/store/store.go` (migration 2, DSN options, startup rule), `internal/store/store_test.go`
- Create: `internal/store/drafts.go`, `internal/store/drafts_test.go`

**Interfaces:**
- Produces (package `store`):
  - `type DraftStatus string` with constants `DraftReserved`, `DraftCreated`, `DraftFailed`, `DraftUnknown`, `DraftDeleted`, `DraftGone`.
  - `type LedgerDraft struct { ID, RevolutID, AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference, ScheduleFor, RequestHash string; CreatedAt time.Time; Amount decimal.Decimal; Status DraftStatus }`. `ID` is a server-generated random 16-hex id.
  - `type Limits struct { MaxPerDay decimal.Decimal; MaxOpen int }`
  - `func (s *Store) ReserveDraft(ctx context.Context, d LedgerDraft, lim Limits, now time.Time, dedupe time.Duration) (got LedgerDraft, deduped bool, err error)`: one transaction. If a row with the same `RequestHash` and status in (reserved, created, unknown) was created within `dedupe`, return it with `deduped=true` and insert nothing. Otherwise check, then insert `d` with status `reserved`: the decimal sum of amounts of rows in `d.Currency` with `created_at > now-24h` and status in (reserved, created, unknown, gone) plus `d.Amount` must be at most `lim.MaxPerDay`; the number of rows with status in (reserved, created, unknown) must be below `lim.MaxOpen`. Errors name which limit was hit and the remaining budget.
  - `func (s *Store) MarkCreated(ctx, id, revolutID string) error` (rejects an empty `revolutID`), `func (s *Store) MarkStatus(ctx, id string, st DraftStatus) error`
  - `func (s *Store) GetDraft(ctx, ledgerID string) (LedgerDraft, bool, error)`, `func (s *Store) GetDraftByRevolutID(ctx, revolutID string) (LedgerDraft, bool, error)`
  - `func (s *Store) Unresolved(ctx) ([]LedgerDraft, error)` (status reserved or unknown), `func (s *Store) OpenCreated(ctx) ([]LedgerDraft, error)` (status created), `func (s *Store) ListDrafts(ctx) ([]LedgerDraft, error)` newest first.
  - `func DraftHash(d LedgerDraft) string`: SHA-256 hex over the JSON encoding of a struct holding account, counterparty, receiver account, amount string, currency, reference and schedule (never a delimiter join).
  - `Open` now uses the DSN options `_txlock=immediate` and `_pragma=busy_timeout(5000)` (verify the exact DSN form against the driver) and, after migrations, marks every row with status `reserved` as `unknown` (a previous process died mid-call).

- [ ] **Step 1:** Write failing tests: `TestMigrationAddsDraftTable` (a version-1 database upgrades without losing transactions), `TestReserveDraftWithinCaps`, `TestReserveDraftConcurrentNeverExceedsCap` (20 goroutines, each with a distinct `RequestHash`, `MaxOpen` 50, amount 100 against a cap of 1000, leave exactly 10 reserved), `TestReserveDraftTwoStoresSameFile` (two `Store` handles on one file, 10 reservations each, total never above the cap), `TestReserveDraftRolling24h` (a draft 23h59m ago counts, 24h01m ago does not, and no UTC-midnight reset), `TestReserveDraftOpenLimit`, `TestReserveDraftDedupesWithinWindow` (same hash twice returns the first with `deduped=true`; after the window a new row), `TestFailedAndDeletedFreeBudget`, `TestGoneCountsForDayNotOpen`, `TestStartupReservedBecomesUnknown` (close and reopen the file), `TestMarkCreatedRejectsEmptyID`, `TestDraftHashDistinguishesFields` (reference `a|2026-12-01` without a schedule differs from reference `a` with that schedule).
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement with parameterised SQL only; amounts stored as TEXT decimals and summed in Go.
- [ ] **Step 4:** Tests pass, also with `go test -race ./internal/store/`.
- [ ] **Step 5:** Commit `feat: payment draft ledger with atomic reservation`.

### Task 4: Draft writer in the Revolut client

**Files:**
- Modify: `internal/revolut/client.go`, `internal/revolut/types.go`
- Create: `internal/revolut/drafts.go`, `internal/revolut/drafts_test.go`

**Interfaces:**
- Consumes: `config.Secret`.
- Produces:
  - The shared request function becomes `do(ctx, method, path, query, body, out)`. It runs the write check first: for any method other than GET/HEAD, if the client was not built by `NewDraftWriter` it returns an error before any I/O; a draft writer additionally allows only `POST /payment-drafts` and `DELETE /payment-drafts/<id>` with `<id>` matching `^[A-Za-z0-9-]{1,64}$` (path-escaped). `do` skips body decoding when `out == nil` and treats 204 as success only where the caller allows it.
  - `func NewDraftWriter(baseURL string, key config.Secret, hc *http.Client) *DraftWriter`, `type DraftWriter struct { *Client }`. Its `http.Client` has `CheckRedirect` returning `http.ErrUseLastResponse` (also when `hc` is supplied: wrap a copy). Its `APIError` hint names `REVOLUT_WRITE_API_KEY`; the read client's hint still names `REVOLUT_API_KEY`.
  - `type DraftPayment struct { AccountID, CounterpartyID, ReceiverAccountID, Currency, Reference string; Amount decimal.Decimal }`, `type PaymentDraftRequest struct { Title, ScheduleFor string; Payment DraftPayment }`
  - `func (w *DraftWriter) CreatePaymentDraft(ctx context.Context, r PaymentDraftRequest) (id string, err error)`: success is exactly HTTP 201 with a non-empty `id` matching the id pattern; 204 or an empty id is an error.
  - `func (w *DraftWriter) DeletePaymentDraft(ctx context.Context, id string) error`: 204 is success; a 404 returns an error for which `IsNotFound` is true.
  - `type PaymentDraftInfo struct { ID, Title, ScheduledFor, Source string; PaymentsCount int }`, `func (w *DraftWriter) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftInfo, error)` (always `source=api`), `func (w *DraftWriter) GetPaymentDraft(ctx context.Context, id string) (PaymentDraftInfo, bool, error)` (`found=false` on 404).
  - The amount in the JSON body is the raw decimal text as a JSON number (a small `jsonNumber` type whose `MarshalJSON` returns `[]byte(d.String())`).
  - Retries: GET unchanged; DELETE retried on 429 and 503; POST retried only on 429, with the existing attempt cap (3 attempts total), never on 5xx or transport errors.
  - `type DraftOutcome` helper: `func DraftOutcomeOf(err error) (definiteFailure bool)`: true for an `APIError` with status 4xx other than 408 and 409, and for a final 429; false (outcome unknown) for 408, 409, 5xx, transport errors and timeouts.

- [ ] **Step 1:** Write failing tests with `httptest`: `TestWriteAllowlistRefusesMoneyEndpoints` (table on a draft writer, each makes zero requests: POST `/pay`, `/transfer`, `/exchange`, `/payment-drafts/abc/payments`, POST `/payment-drafts/abc`, PATCH `/payment-drafts/abc`, PATCH `/payment-drafts/abc/payments/def`, DELETE `/payment-drafts/abc/payments/def`, PUT any, DELETE `/payment-drafts`, DELETE `/payment-drafts/../pay`, DELETE with a 65-char id), `TestReadClientRefusesWrites` (a client from `New` refuses `POST /payment-drafts` and `DELETE /payment-drafts/abc` with zero requests), `TestWriteClientDoesNotFollowRedirect` (a 307 to `/pay` produces exactly one request and an error), `TestCreateDraftBodyAmountExact` (body contains `"amount":10.5` unquoted, `0.001` stays `0.001`, the receiver account is omitted when empty, shape `title`/`payments`), `TestCreateDraftRequires201AndID` (204 and an empty id are errors), `TestCreateDraftNotRetriedOn503` (exactly 1 request), `TestCreateDraftRetriedOn429` (429 then 201 gives exactly 2 requests), `TestCreateDraftTransportErrorNotRetried`, `TestDraftOutcomeClassification` (400, 401, 403, 404, 422, final 429 are definite; 408, 409, 500, 502, 503, timeout are unknown), `TestDeleteDraftPathEscapesID`, `TestDeleteDraft204AndNotFound`, `TestListDraftsUsesSourceAPI`, `TestGetDraftNotFound`, `TestWriteErrorsHideKeyAndNameWriteKeyEnv`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit `feat: draft writer limited to create and delete`.

### Task 5: Draft service

**Files:**
- Create: `internal/service/drafts.go`, `internal/service/drafts_test.go`
- Modify: `internal/service/service.go` (fields only)

**Interfaces:**
- Consumes: Task 2 policy, Task 3 ledger, Task 4 writer, existing `Service.Accounts` (`AccountView{ID, Currency, State}`).
- Produces:
  - `type DraftsAPI interface { CreatePaymentDraft(ctx context.Context, r revolut.PaymentDraftRequest) (string, error); DeletePaymentDraft(ctx context.Context, id string) error; ListPaymentDrafts(ctx context.Context) ([]revolut.PaymentDraftInfo, error); GetPaymentDraft(ctx context.Context, id string) (revolut.PaymentDraftInfo, bool, error) }`
  - `func (s *Service) WithDrafts(api DraftsAPI, pol *policy.Policy) *Service` (requires `WithStore`; otherwise draft methods return `"payment drafts not configured"`); `func (s *Service) DraftsEnabled() bool`.
  - `type DraftPaymentInput struct { AccountID, CounterpartyID, Amount, Currency, Reference, ScheduleFor string }` (no receiver account; it comes from the policy).
  - `type DraftResult struct { DraftID, LedgerID, Status, Amount, Currency, Counterparty, ScheduleFor, NextStep string; Deduplicated bool }`, snake_case JSON. `DraftID` is the **Revolut** id (empty when none yet). `Status` is one of `created`, `in_progress`, `unknown`. `NextStep` for `created` is `"Open the Revolut Business app, review the draft and send it there. This assistant cannot send, approve or edit payments."`; for `unknown` it says the outcome is not known and to check the Revolut app before trying again.
  - `func (s *Service) DraftPayment(ctx context.Context, in DraftPaymentInput, now time.Time) (DraftResult, error)`. Order: parse amount and schedule; `policy.Validate`; the source account must exist in `Accounts()`, have `State == "active"` and `Currency == in.Currency`; `resolveUnresolved` (below); `ReserveDraft` (limits from `policy.Limits`, 10-minute dedupe); if deduplicated return the existing row (`in_progress` when it has no Revolut id and status reserved, `unknown` when unknown, otherwise `created`); build the request with title `revolut-mcp <ledger id>` and the policy-pinned receiver account; run the create call and every ledger update on `context.WithoutCancel(ctx)` bounded by a 45 s timeout; on success `MarkCreated`; when `DraftOutcomeOf` says definite failure, `MarkStatus(DraftFailed)` and return the error; otherwise `MarkStatus(DraftUnknown)` and return an error saying the outcome is unknown.
  - `resolveUnresolved(ctx)`: list Revolut drafts once; for each ledger row with status reserved or unknown, a draft whose title equals `revolut-mcp <ledger id>` gives `MarkCreated`; a row older than 2 minutes with no matching title becomes `DraftGone` (counts toward the cap, frees the open slot); a row younger than 2 minutes is left alone. For each ledger row with status `created`: if its id is missing from the list, confirm with `GetPaymentDraft`; only `found=false` makes it `DraftGone`. Runs at the start of `DraftPayment` and `ListPaymentDrafts`. If the Revolut list call fails, `DraftPayment` fails closed (error) rather than reserving.
  - `type PaymentDraftView struct { ID, Title, ScheduledFor, Source string; PaymentsCount int; CreatedByThisServer bool }`; `func (s *Service) ListPaymentDrafts(ctx context.Context) ([]PaymentDraftView, error)`: titles pass through `redact.CleanText` and are untrusted text; runs `resolveUnresolved` first.
  - `func (s *Service) DeletePaymentDraft(ctx context.Context, revolutID string) error`: only a ledger row found by Revolut id with status `created`; otherwise the error `"not a draft created by this server"` and zero API calls; then `DeletePaymentDraft`; success marks `DraftDeleted`; a not-found result marks `DraftGone` and returns a message that the draft no longer exists (it may already have been sent).

- [ ] **Step 1:** Write failing tests with a fake `DraftsAPI`, a real store in `t.TempDir()` and a test policy: `TestDraftPaymentHappyPath` (one create call, body and title format, ledger row `created`, result `DraftID` is the Revolut id and `LedgerID` is set), `TestDraftPaymentRejectsNonAllowlisted` (zero API calls, zero ledger rows), `TestDraftPaymentRejectsOverCap`, `TestDraftPaymentDayCapAcrossCalls`, `TestDraftPaymentUnknownAccountRejected`, `TestDraftPaymentRejectsCrossCurrencySource` (source account in GBP, payment in EUR), `TestDraftPaymentRejectsInactiveSource`, `TestDraftPaymentUsesPinnedReceiverAccount`, `TestDraftPaymentDedupe` (the second identical call makes no API call and returns the same ids with `Deduplicated`), `TestCancelledCreateStillRecorded` (cancel the request context during the fake's create; the ledger row ends `created` or `unknown`, never `reserved`), `TestUnknownOutcomeStillCounts` (transport error then a draft that would exceed the day cap is rejected), `TestUnknownResolvedByTitle` (after an unknown outcome the fake lists a draft with the ledger title, and the next call records its Revolut id and `created`), `TestUnknownAbsentBecomesGone` (older than 2 minutes and not listed counts toward the day cap but not the open count), `TestApiRejectionFreesBudget` (400 marks `failed`), `TestCreatedMissingFromListConfirmedBeforeGone` (list lacks it but `GetPaymentDraft` finds it, so it stays `created`), `TestListFailureFailsClosed`, `TestDeleteOnlyOwnDrafts` (a human-made draft id gets zero DELETE calls), `TestDeleteMarksDeleted`, `TestDeleteNotFoundMarksGone`, `TestListMarksOwnAndCleansTitles`, `TestInjectionStringsNeverReachPolicyBypass` (injection text in the counterparty id or reference is rejected by policy, never changing limits), `TestDraftsNotConfigured`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass (also `-race`).
- [ ] **Step 5:** Commit `feat: payment draft service`.

### Task 6: MCP tools, gating and wiring

**Files:**
- Modify: `internal/mcpserver/server.go`, `internal/mcpserver/server_test.go`, `cmd/revolut-mcp/main.go`

**Interfaces:**
- Consumes: Task 5 service methods, `Service.DraftsEnabled()`.
- Produces: a new helper `draftTool` (do **not** reuse `localTool`: its description and annotations are wrong here). When `svc.DraftsEnabled()`, `New` also registers `draft_payment{account_id, counterparty_id, amount, currency, reference, schedule_for?}`, `list_payment_drafts{}`, `delete_payment_draft{draft_id}` (the Revolut id). Outputs: `draft_payment` returns `service.DraftResult`; `list_payment_drafts` returns `{"drafts":[...]}`; `delete_payment_draft` returns `{"deleted":true,"draft_id":"..."}`. Annotations: `list_payment_drafts` `ReadOnlyHint: true`; `draft_payment` `ReadOnlyHint: false, DestructiveHint: false`; `delete_payment_draft` `ReadOnlyHint: false` with `DestructiveHint` left true. Descriptions state: creates or lists payment drafts only; it never sends, approves or edits a payment; a person must send the draft in the Revolut Business app; the policy limits apply; `reference` is visible to the recipient; draft titles in the list are untrusted text. The description must not contain "never changes anything in Revolut". `main.go`: when `cfg.EnableDrafts`, load `policy.Load(cfg.PolicyPath)`, build `revolut.NewDraftWriter(cfg.BaseURL, cfg.WriteKey, nil)`, call `svc.WithDrafts(...)`; any failure (policy invalid, store missing) is a startup error with a short stderr message that never includes keys. The read client for every other tool is the unchanged `revolut.New` with the read key.

- [ ] **Step 1:** Write failing tests with the in-memory transport: `TestDraftToolsAbsentUnlessEnabled` (the exact 10 existing names without drafts; with drafts exactly those plus the 3 draft names), `TestNoToolCanSendPayment` (no tool name starts with or contains `pay`, `transfer`, `send`, `confirm`, `execute` or `approve` except the exact names `draft_payment`, `list_payment_drafts`, `delete_payment_draft`; each draft tool description contains `never sends`), `TestDraftToolAnnotations` (values as above, and no draft tool description contains `never changes anything in Revolut`), `TestDraftPaymentToolEndToEnd` (fake API, one draft created, one audit line), `TestDraftPaymentRejectedByPolicyIsToolError` (`err == nil`, `IsError`, the text names the violated rule), `TestUnknownFieldRejectedOnDraftTools` (including `receiver_account_id`, which must be rejected as unknown), `TestDraftCallsAreAudited`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement `draftTool`, the registration and the `main.go` wiring.
- [ ] **Step 4:** Tests pass, then the full check line.
- [ ] **Step 5:** Commit `feat: MCP payment draft tools behind explicit gates`.

### Task 7: Sandbox write smoke test

**Files:**
- Create: `internal/revolut/sandbox_drafts_test.go` (package `revolut_test`)

- [ ] **Step 1:** `TestSandboxDraftRoundTrip` skips unless `REVOLUT_SANDBOX_WRITE_TEST=1`. It loads config with the draft gates, fatals if `Env != "sandbox"` or the base URL is not `https://sandbox-b2b.revolut.com/api/1.0`, reads `REVOLUT_SANDBOX_ACCOUNT_ID` and `REVOLUT_SANDBOX_COUNTERPARTY_ID` (skips if missing), creates a 1-unit draft with a title `revolut-mcp <random hex>`, `defer`s the delete, then asserts: the returned id appears in `ListPaymentDrafts` (this settles the id format question), `GetPaymentDraft` finds it, and its title round-trips exactly. It also tries a `schedule_for` of tomorrow and records in the test log whether Revolut accepts it. It then deletes and asserts a following `GetPaymentDraft` reports not found. It logs ids only.
- [ ] **Step 2:** `go test ./internal/revolut -run SandboxDraft -v` shows SKIP; `go vet` compiles it.
- [ ] **Step 3:** Commit `test: gated sandbox draft round trip`.

### Task 8: Docs and CLAUDE.md

**Files:**
- Modify: `docs/tools.md`, `CLAUDE.md`
- Create: `docs/payment-drafts-setup.md`

- [ ] **Step 1:** `docs/payment-drafts-setup.md`: why drafts only; the threat model from the design note, stated plainly (what the limits protect against and what they don't, including that the key can edit app-made drafts and that a shell-capable client as the same OS user can read the key and the policy file); create a separate API key in the Revolut Business API console with **only** `payment-drafts:write` and `payment-drafts:read`; the env vars and the keychain wrapper pattern from `docs/tools.md` (the write key never goes in a client config file); the policy file with a full example and the meaning of every field (reference rules, pinned receiver account, no scheduling by default); turning on Revolut payment approval rules so a second person approves; how to review and send drafts in the app; what an `unknown` status means; how to revoke (delete the key).
- [ ] **Step 2:** `docs/tools.md`: the three tools (inputs, outputs, side effects, required key permission) and a "Gates" section.
- [ ] **Step 3:** `CLAUDE.md` (**needs the user's explicit approval before this step runs, because it changes security-rule text**): update the architecture line 35 (`draft/confirm state` becomes `payment-draft ledger and limits`), ground rule 2 (confirmation is the human sending the draft in the Revolut app; the model can create and delete its own drafts only), the Phase 3 line (the three draft tools and the gates instead of the four `draft_*`/`confirm_*` tools), the security requirement at line 72 (drafts expire, confirmation hash: replaced by ledger-based dedupe, rolling caps and crash-safe reconciliation), line 73 (idempotency keys: drafts have no `request_id`, so the create call is never retried except on 429 and duplicates are prevented by the ledger), and the required-tests line 81 (replace draft expiry and confirmation-hash with write-path allowlist, unknown-outcome counting, concurrency caps, allowlist rejection, limit enforcement, prompt-injection strings).
- [ ] **Step 4:** Full check line passes; commit `docs: payment drafts setup and tools`.

### Task 9: Request signing (implemented 2026-11-26; sandbox check, Step 3, still open)

> Unblocked: the message construction text is now in `docs/revolut-signing.md`. As built: concrete `revolut.Signer` with `LoadSigner` (no interface), and separate key paths for the read and write keys. The text below is the original plan.

**Files:**
- Create: `internal/revolut/signing.go`, `internal/revolut/signing_test.go`, `docs/revolut-signing.md`
- Modify: `internal/revolut/client.go` (the optional signer hook), `internal/config/config.go`, `cmd/revolut-mcp/main.go`

**Why blocked:** the spec says the signature headers are "required when your API key has signing enabled" and only describes the signature as a Base64 Ed25519 signature of "the request data", linking to a "Message construction" page that cannot be fetched here. Signing is therefore needed only if the user's key has signing on (for example a key created for the Accounts product may come with it), and the byte layout must not be guessed.

- [ ] **Step 0 (gate):** If `docs/revolut-signing.md` does not exist or lacks the exact message construction text pasted from Revolut's "Make a request, Message construction" section plus one worked example (message, private key, signature), STOP and ask the user for it.
- [ ] **Step 1:** Write a failing test that pins the worked example from the doc: `TestSignMatchesRevolutExample`, plus `TestSignChangesWithBody` and `TestSignChangesWithTimestamp`, and `TestSignerHeadersAdded` (a fake signer receives method, path and the exact body bytes; `Revolut-Api-Timestamp` is Unix milliseconds).
- [ ] **Step 2:** Implement `type Signer interface { Sign(method, path, rawQuery string, body []byte, tsMillis int64) (signature string, err error) }`, `func (c *Client) WithSigner(s Signer) *Client` (headers added on every request, including the draft writer's), and `type Ed25519Signer` with `func NewEd25519Signer(pemPath string) (*Ed25519Signer, error)` (PKCS#8 PEM private key; the file must be a regular file with mode 0600) using the standard library `crypto/ed25519`. Config: `REVOLUT_SIGNING_KEY_PATH` (never logged); `main.go` applies the signer to the read client and the draft writer when set.
- [ ] **Step 3:** If a sandbox key with signing is available, run the Phase 1 sandbox smoke test and the Task 7 test with signing on; record the result in `docs/revolut-signing.md`.
- [ ] **Step 4:** Full check line; commit `feat: Ed25519 request signing`.
