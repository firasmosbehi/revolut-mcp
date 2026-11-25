# Revolut MCP Phase 2 (Local Analysis) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a local SQLite cache of transactions and five tools on top of it: `sync_transactions`, `spending_summary`, `find_recurring`, `detect_anomalies`, `export_csv`.

**Architecture:** `internal/store` owns SQLite. `internal/analysis` holds pure functions over `[]store.Tx` (no I/O). `internal/export` writes CSV. `internal/service/local.go` wires sync and analysis behind the existing `Service`. `internal/mcpserver` registers the tools. Revolut is still only read; Phase 2 writes only to a local database file and a local CSV export directory.

**Tech Stack:** Go 1.27, `modernc.org/sqlite` v1.63.0 (pure Go, no CGO; named in CLAUDE.md Go conventions), `database/sql`, `encoding/csv`, existing deps.

**Spec:** [CLAUDE.md](../../../CLAUDE.md) (Phase 2 tools, security requirements, testing). Builds on `docs/superpowers/plans/2026-11-25-phase1-read-only.md`. Optional webhook ingestion from CLAUDE.md is **out of scope**: it needs an HTTP listener, which contradicts "stdio only, never exposed over HTTP".

## Global Constraints

- All Phase 1 global constraints still hold (sandbox default, secret handling, no `float64` in the money path, errors wrapped with `%w`, context through all I/O, strict input schemas, tool names snake_case, untrusted text is data).
- Only new dependency: `modernc.org/sqlite` v1.63.0. Ask before adding any other.
- Money is stored as TEXT decimal strings and aggregated in Go with `decimal.Decimal`. Never use SQL `SUM`, `REAL` or `float64` for money.
- Never combine different currencies in one total, median or comparison.
- Store only what `TxView` already exposes after cleaning and masking: no raw IBANs, account numbers or card numbers, and no raw merchant text that bypassed `redact.CleanText`.
- Files created by this phase use mode 0600 and directories 0700.
- Database path: `REVOLUT_MCP_DB`, default `<os.UserConfigDir()>/revolut-mcp/revolut-<env>.db`. Export dir: `REVOLUT_MCP_EXPORT_DIR`, default `<os.UserConfigDir()>/revolut-mcp/exports`.
- A "spend" is a transaction with `State == "completed"`, `Amount < 0` and `Type != "transfer"`. Transfers between own accounts, declined, reverted, pending and positive amounts are never spend.
- Time bucketing and all comparisons use UTC.
- Local-writing tools (`sync_transactions`, `export_csv`) set `ReadOnlyHint: false` and their descriptions say they write only local files and never change anything in Revolut. The other tools keep `ReadOnlyHint: true`.
- Checks before any task counts as done: `go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test ./...`

## Review Focus

1. **Cross-currency totals.** GBP and EUR spend must never be added together. Test: Task 3 `TestSpendingSummarySeparatesCurrencies`.
2. **Sync idempotency.** Syncing twice, or a pending transaction later completing, leaves exactly one row per (id, account) with the latest values. Test: Task 2 `TestUpsertIsIdempotentAndUpdates`, Task 7 `TestSyncRerunNoDuplicates`.
3. **CSV formula injection.** Merchant or reference values such as `=HYPERLINK("http://x","y")`, `+cmd`, `@SUM(A1)`, `-2+3` must be neutralised, while amount columns stay numeric. Test: Task 6 `TestSafeCell`, `TestWriteCSVNeutralisesFormulas`.
4. **Dense time windows.** A sync window that returns 1000 transactions must be split, never silently truncated. Test: Task 7 `TestSyncSplitsDenseWindow`.
5. **Sandbox and production data mixing.** A database created for `sandbox` must refuse to open as `production`. Test: Task 2 `TestOpenRefusesEnvMismatch`.

---

### Task 1: Config paths

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces: `Config` gains `DBPath string` and `ExportDir string`. `Load` fills them from `REVOLUT_MCP_DB` / `REVOLUT_MCP_EXPORT_DIR`, else the defaults in Global Constraints (the env segment of the DB filename is the resolved `Env`). Follow how `AuditPath` is derived.

- [ ] **Step 1:** Write failing tests `TestLoadDBPathDefaultsPerEnv` (sandbox and production give different default filenames), `TestLoadDBPathOverride`, `TestLoadExportDirDefaultAndOverride`.
- [ ] **Step 2:** Run `go test ./internal/config/`, confirm failure.
- [ ] **Step 3:** Implement the two fields in `Load`.
- [ ] **Step 4:** Run the tests, confirm they pass.
- [ ] **Step 5:** Commit `feat: config paths for local database and exports`.

### Task 2: SQLite store

**Files:**
- Create: `internal/store/store.go`, `internal/store/store_test.go`
- Modify: `go.mod`, `go.sum` (add `modernc.org/sqlite` v1.63.0)

**Interfaces:**
- Produces (package `store`):
  - `type Tx struct { ID, AccountID, Type, State string; CreatedAt time.Time; Amount decimal.Decimal; Currency string; Fee decimal.Decimal; Merchant, Reference, Counterparty string }`. `Fee` is the zero decimal when absent.
  - `type Query struct { From, To time.Time; AccountID string; States []string }`. `From` is inclusive, `To` is exclusive, a zero time means unbounded, empty `States` means any.
  - `func Open(path, env string) (*Store, error)`, `func (*Store) Close() error`
  - `func (*Store) Upsert(ctx context.Context, txs []Tx) (inserted, updated int, err error)`. The primary key is (ID, AccountID). A row whose content is identical counts as neither inserted nor updated.
  - `func (*Store) Query(ctx context.Context, q Query) ([]Tx, error)`, ordered by `created_at` DESC, then `id`, then `account_id`.
  - `func (*Store) SyncedThrough(ctx context.Context, accountID string) (time.Time, bool, error)`, `func (*Store) SetSyncedThrough(ctx context.Context, accountID string, t time.Time) error`

- [ ] **Step 1:** Write failing tests (use `t.TempDir()`):
  - `TestOpenCreatesFileMode0600AndDir0700`.
  - `TestOpenRefusesEnvMismatch`: create with `"sandbox"`, reopen with `"production"` returns an error that names both envs.
  - `TestUpsertIsIdempotentAndUpdates`: insert 3 rows; re-upsert the same gives `(0,0)`; change one row's state from `pending` to `completed` gives `(0,1)`; `Query` returns 3 rows, with the updated one `completed`.
  - `TestAmountRoundTripsExactly`: `-0.1` and `1234.567` come back equal via `Equal`.
  - `TestQueryFilters`: by account, range (`From` inclusive, `To` exclusive), states; ordering as specified.
  - `TestSyncedThroughRoundTrip`: unset gives `ok=false`; set then get returns the same instant, UTC.
- [ ] **Step 2:** Run `go test ./internal/store/`, confirm failure.
- [ ] **Step 3:** Implement. Create the dir (0700) and file (0600) before `sql.Open("sqlite", path)`. Schema versioning with `PRAGMA user_version` (migration 1 creates `transactions`, `sync_state`, `meta`); `meta` holds `env`. Amounts as TEXT, times as RFC 3339 UTC TEXT.
- [ ] **Step 4:** Run the tests, confirm they pass.
- [ ] **Step 5:** Commit `feat: sqlite transaction store`.

### Task 3: Spending summary

**Files:**
- Create: `internal/analysis/spend.go`, `internal/analysis/spend_test.go`

**Interfaces:**
- Consumes: `store.Tx`.
- Produces (package `analysis`):
  - `func IsSpend(t store.Tx) bool` implements the Global Constraints definition.
  - `func MerchantKey(t store.Tx) string`: lower-cased, whitespace-collapsed `Merchant`; if empty, the same for `Counterparty`; if still empty `"(unknown)"`.
  - `type SpendGroup struct { Key, Currency string; Total decimal.Decimal; Count int }`. `Total` is positive.
  - `func SpendingSummary(txs []store.Tx, groupBy string, top int) ([]SpendGroup, error)`. `groupBy` is `"month"` (key `YYYY-MM`, UTC) or `"merchant"` (key `MerchantKey`); anything else is an error. Output order: for `month`, key ascending then currency; for `merchant`, per currency by total descending then key. `top > 0` keeps only the first `top` groups per currency (merchant mode only).

- [ ] **Step 1:** Write failing tests: `TestIsSpend` (table over state/type/sign), `TestSpendingSummaryByMonth` (UTC month boundary: `2026-01-31T23:59:59Z` vs `2026-02-01T00:00:00Z`), `TestSpendingSummaryByMerchantTop`, `TestSpendingSummarySeparatesCurrencies` (GBP and EUR for the same merchant give two groups), `TestSpendingSummaryIgnoresTransfersAndPending`, `TestSpendingSummaryRejectsBadGroupBy`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement with `decimal` sums.
- [ ] **Step 4:** Run, confirm pass.
- [ ] **Step 5:** Commit `feat: spending summary analysis`.

### Task 4: Recurring payments

**Files:**
- Create: `internal/analysis/recurring.go`, `internal/analysis/recurring_test.go`

**Interfaces:**
- Consumes: `IsSpend`, `MerchantKey` (Task 3).
- Produces:
  - `type Recurring struct { Key, Currency, Cadence string; Amount decimal.Decimal; IntervalDays, Count int; LastSeen, NextExpected time.Time }`
  - `func FindRecurring(txs []store.Tx, minOccurrences int) []Recurring`. `minOccurrences <= 0` means 3.
  - Rules, per (`MerchantKey`, currency) over spend rows sorted by `CreatedAt`:
    - Need at least `minOccurrences` rows.
    - Intervals are whole-day differences between consecutive UTC dates.
    - The median interval selects the cadence: weekly 6-8, biweekly 13-15, monthly 27-33, quarterly 85-95, yearly 355-375 days. No match means not recurring.
    - At least 80% of intervals must lie inside the matched window.
    - At least 80% of amounts (absolute) must be within 10% of the median amount, else not recurring.
    - `Amount` is the median amount, `NextExpected` is `LastSeen + median interval` days.
  - Output is sorted by `Amount` descending within currency, then key.

- [ ] **Step 1:** Write failing tests: `TestRecurringMonthly` (6 charges 30±1 days apart), `TestRecurringWeekly`, `TestRecurringRejectsIrregular`, `TestRecurringRejectsVariableAmount`, `TestRecurringNeedsMinOccurrences` (2 charges with minimum 3 gives none), `TestRecurringSeparatesCurrencies`, `TestRecurringNextExpected`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run, confirm pass.
- [ ] **Step 5:** Commit `feat: recurring payment detection`.

### Task 5: Anomaly detection

**Files:**
- Create: `internal/analysis/anomaly.go`, `internal/analysis/anomaly_test.go`

**Interfaces:**
- Produces:
  - `type Anomaly struct { TxID, AccountID, Rule, Reason, Currency string; Amount decimal.Decimal; CreatedAt time.Time }`
  - `func DetectAnomalies(txs []store.Tx, from, to time.Time) []Anomaly`. `txs` is the whole baseline history; only anomalies whose `CreatedAt` lies in `[from, to)` are returned; ordered by `CreatedAt` descending then `TxID`. All rules use spend rows and absolute amounts, per currency. Median of an even count is the mean of the two middle values; MAD is the median of `|x - median|`.
  - Rule `large_amount`: group (`MerchantKey`, currency) with at least 5 spend rows other than the candidate; else the whole currency with at least 10 other rows; else no check. Flag when `x > median + 5*MAD` AND `x >= 2*median` (the second condition handles MAD = 0).
  - Rule `new_merchant_large`: the candidate is the earliest spend row for its `MerchantKey` in `txs`, the currency has at least 10 other spend rows, and `x >= 3 * currency median`.
  - Rule `duplicate_charge`: another spend row with the same `MerchantKey`, currency and amount, a different (ID, AccountID), created within 24 hours before the candidate. `Reason` names the earlier transaction id.
  - A transaction can trigger several rules; each is a separate `Anomaly`. `Reason` is a plain one-sentence explanation containing the numbers.

- [ ] **Step 1:** Write failing tests: `TestLargeAmountFlagged`, `TestLargeAmountNotFlaggedWhenNormal`, `TestLargeAmountZeroMADUsesTwiceMedian`, `TestNeedsEnoughHistory` (too few samples gives none), `TestNewMerchantLarge`, `TestDuplicateCharge`, `TestOnlyReportsWithinRange`, `TestAnomaliesNeverMixCurrencies`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run, confirm pass.
- [ ] **Step 5:** Commit `feat: anomaly detection rules`.

### Task 6: CSV export

**Files:**
- Create: `internal/export/csv.go`, `internal/export/csv_test.go`

**Interfaces:**
- Consumes: `store.Tx`.
- Produces (package `export`):
  - `const MaxRows = 50000`
  - `func SafeCell(s string) string`: if the first rune is one of `= + - @`, TAB or CR, return `"'" + s`; else `s`.
  - `func WriteCSV(w io.Writer, txs []store.Tx) error`. Header `id,account_id,created_at,type,state,amount,currency,fee,merchant,reference,counterparty`. `created_at` is RFC 3339 UTC; `amount` and `fee` are `decimal.String()` and are NOT passed through `SafeCell`; `id,account_id,type,state,currency` are written as given; `merchant,reference,counterparty` go through `SafeCell`. More than `MaxRows` rows is an error telling the caller to narrow the range.
  - `func WriteFile(dir string, txs []store.Tx, now time.Time) (path string, err error)`: `MkdirAll(dir, 0o700)`; file `transactions-<now UTC 20060102T150405Z>-<8 hex chars from crypto/rand>.csv` opened with `O_WRONLY|O_CREATE|O_EXCL` mode 0600; the filename never contains caller-supplied text.

- [ ] **Step 1:** Write failing tests: `TestSafeCell` (table: `=HYPERLINK("http://x","y")`, `+cmd`, `@SUM(A1)`, `-2+3`, `\tx`, `\rx` are prefixed; `Netflix`, `ok=fine` are not), `TestWriteCSVNeutralisesFormulas` (parse the output with `encoding/csv`; a merchant `=1+1` comes back as `'=1+1`; an amount `-12.5` is unchanged), `TestWriteCSVRowCap` (50001 rows error), `TestWriteFileModeAndName` (0600, regex on the name, a second call in the same second creates a different file), `TestWriteCSVRoundTripsCommasAndQuotes`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement with `encoding/csv`.
- [ ] **Step 4:** Run, confirm pass.
- [ ] **Step 5:** Commit `feat: csv export with formula-injection guard`.

### Task 7: Service sync and local analysis

**Files:**
- Create: `internal/service/local.go`, `internal/service/localviews.go`, `internal/service/local_test.go`
- Modify: `internal/service/service.go` (add a `local` field), if needed

**Interfaces:**
- Consumes: Task 1-6 packages, existing `Service.Accounts`, `Service.Transactions`, `ParseRange`, `API`.
- Produces:
  - `func (s *Service) WithStore(st *store.Store, exportDir string) *Service` (returns `s`). Without it, every local method returns an error `"local store not configured"`.
  - `type SyncOptions struct { Account string; Days int }`: `Days` is the backfill window when an account has no cursor (default 365, maximum 366).
  - `type AccountSync struct { AccountID string; Fetched, Inserted, Updated int; SyncedThrough string }`, `type SyncResult struct { Accounts []AccountSync }`, JSON snake_case tags.
  - `func (s *Service) Sync(ctx context.Context, o SyncOptions, now time.Time) (SyncResult, error)`: for each account (all, or `o.Account` which must be one of `Accounts()`), start at the stored cursor minus 3 days (to pick up pending to completed changes) or `now - Days`, and walk 7-day windows up to `now`. A window is fetched via `Transactions(TxFilter{From, To, Account, Limit: 1000})`; if it returns exactly 1000 rows the window is split in half and refetched, recursively, down to a 1-hour window, which still returning 1000 is an error. After a fully successful account, `SetSyncedThrough(now)`. A failure in one account does not advance that account's cursor and returns the error. Convert `TxView` to `store.Tx` by parsing its decimal and RFC 3339 strings.
  - `type LocalFilter struct { From, To, Account string }` (From and To as in `ParseRange`).
  - `func (s *Service) SpendingSummary(ctx, f LocalFilter, groupBy string, top int, now time.Time) ([]SpendGroupView, error)`
  - `func (s *Service) Recurring(ctx, account string, lookbackDays, minOccurrences int, now time.Time) ([]RecurringView, error)` (lookback default 365, maximum 366)
  - `func (s *Service) Anomalies(ctx, f LocalFilter, now time.Time) ([]AnomalyView, error)` (baseline = the 365 days before the range end, same account filter)
  - `func (s *Service) Export(ctx, f LocalFilter, state string, now time.Time) (ExportResult, error)`, `ExportResult{Path string; Rows int}`
  - Views in `localviews.go`, all money as strings, times RFC 3339 UTC, snake_case JSON tags: `SpendGroupView{Key, Currency, Total string; Count int}`, `RecurringView{Key, Currency, Cadence, Amount string; IntervalDays, Count int; LastSeen, NextExpected string}`, `AnomalyView{TransactionID, AccountID, Rule, Reason, Amount, Currency, CreatedAt string}`. Local queries on an empty store return an empty slice and no error.

- [ ] **Step 1:** Write failing tests with a fake `API` (reuse the existing fake where possible) and a real store in `t.TempDir()`:
  - `TestSyncRerunNoDuplicates`: sync twice, `Query` row count is unchanged and the second call reports `Inserted == 0`.
  - `TestSyncPicksUpPendingToCompleted`: a pending tx becomes completed in the fake; the next sync (cursor minus overlap) updates it.
  - `TestSyncSplitsDenseWindow`: a fake returning 1000 rows for a 7-day window and fewer for a half-window; assert all rows are stored, none lost, requests bounded.
  - `TestSyncDenseHourErrors`: the fake always returns 1000 rows; `Sync` errors and the cursor is not advanced.
  - `TestSyncFailureKeepsCursor`.
  - `TestSyncUnknownAccountRejected`.
  - `TestLocalMethodsNeedStore`.
  - `TestSpendingSummaryFromStore`, `TestRecurringFromStore`, `TestAnomaliesFromStore` (end-to-end over stored rows), `TestExportWritesFileAndCounts`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run, confirm pass.
- [ ] **Step 5:** Commit `feat: service sync and local analysis`.

### Task 8: MCP tools, wiring, docs

**Files:**
- Modify: `internal/mcpserver/server.go`, `internal/mcpserver/server_test.go`, `cmd/revolut-mcp/main.go`, `docs/tools.md`, `CLAUDE.md` (Phase 2 status line only)

**Interfaces:**
- Consumes: Task 7's `Service` methods and `WithStore`; `config.Config.DBPath/ExportDir`.
- Produces: tools `sync_transactions{account?, days?}`, `spending_summary{from?, to?, account?, group_by (month|merchant, required), top?}`, `find_recurring{account?, lookback_days?, min_occurrences?}`, `detect_anomalies{from?, to?, account?}`, `export_csv{from?, to?, account?, state?}`. Outputs are wrapper objects: `{"accounts":[...]}`, `{"groups":[...]}`, `{"recurring":[...]}`, `{"anomalies":[...]}`, `{"path":"...","rows":N}`. `sync_transactions` and `export_csv` are registered with `ReadOnlyHint: false` through a second helper `localTool` and a description suffix replacing the "Read-only" sentence with "Writes only local files; never changes anything in Revolut." The other three use the existing `tool` helper. `main.go` opens the store with `store.Open(cfg.DBPath, cfg.Env)`, defers `Close`, and calls `svc.WithStore(st, cfg.ExportDir)`; failure to open is a startup error with a short stderr message.

- [ ] **Step 1:** Write failing tests with the in-memory transport, a fake API and a temp store:
  - `TestToolListIncludesLocalTools`: the exact 10-name set; no tool name starts with `draft_`, `confirm_`, `create_`, `pay`, `transfer`, `send`; the `ReadOnlyHint` values are as specified.
  - `TestSyncThenAnalysisEndToEnd`: sync, then `spending_summary`, `find_recurring`, `detect_anomalies` return the expected structured output for a small fixture.
  - `TestExportCSVTool`: the file exists under the temp export dir, mode 0600, rows match.
  - `TestLocalToolsAreAudited`: each local tool call writes exactly one audit line.
  - `TestSpendingSummaryRejectsBadGroupBy`: a tool-level error (`err == nil`, `IsError`).
  - `TestUnknownFieldRejectedOnLocalTools`.
- [ ] **Step 2:** Run, confirm failure.
- [ ] **Step 3:** Implement the five tools and `main.go` wiring. Update `docs/tools.md`: each new tool (inputs, outputs, side effects, required key permission), the new env vars (`REVOLUT_MCP_DB`, `REVOLUT_MCP_EXPORT_DIR`), and the per-environment database note. In CLAUDE.md change only the Phase 2 line to mark it implemented, and add a note that webhook ingestion is intentionally not implemented (stdio only).
- [ ] **Step 4:** Run the tests and the full check line, confirm pass.
- [ ] **Step 5:** Commit `feat: MCP tools for sync, spending, recurring, anomalies, export`.
