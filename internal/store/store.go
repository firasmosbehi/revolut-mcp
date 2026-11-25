// Package store is the local SQLite cache of transactions. Money is kept as
// TEXT decimal strings and never aggregated in SQL.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"
)

type Tx struct {
	ID, AccountID, Type, State string
	CreatedAt                  time.Time
	Amount                     decimal.Decimal
	Currency                   string
	Fee                        decimal.Decimal
	Merchant, Reference        string
	Counterparty               string
}

// Query: From inclusive, To exclusive, zero time unbounded, empty States any.
type Query struct {
	From, To  time.Time
	AccountID string
	States    []string
}

type Store struct{ db *sql.DB }

// Fixed width so that lexical order equals chronological order.
const tsFormat = "2006-01-02T15:04:05.000000000Z"

func fmtTS(t time.Time) string { return t.UTC().Format(tsFormat) }

const migration1 = `
CREATE TABLE transactions (
  id TEXT NOT NULL, account_id TEXT NOT NULL, type TEXT NOT NULL, state TEXT NOT NULL,
  created_at TEXT NOT NULL, amount TEXT NOT NULL, currency TEXT NOT NULL, fee TEXT NOT NULL,
  merchant TEXT NOT NULL, reference TEXT NOT NULL, counterparty TEXT NOT NULL,
  PRIMARY KEY (id, account_id)
);
CREATE INDEX transactions_created_at ON transactions(created_at);
CREATE TABLE sync_state (account_id TEXT PRIMARY KEY, synced_through TEXT NOT NULL);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`

// Open creates (0700 dir, 0600 file) or opens the database at path. A
// database created for one env refuses to open for another.
func Open(path, env string) (*Store, error) {
	dir := filepath.Dir(path)
	_, statErr := os.Stat(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	if statErr != nil { // we created it; never touch a pre-existing parent such as $HOME
		_ = os.Chmod(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create db file: %w", err)
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil { // OpenFile mode only applies on creation
		return nil, fmt.Errorf("chmod db file: %w", err)
	}
	// _txlock=immediate takes the write lock at BEGIN so read-then-write
	// transactions (draft reservation) serialise across handles and processes;
	// busy_timeout makes waiters queue instead of failing with SQLITE_BUSY.
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// ponytail: single connection serialises access; fine for a local stdio server.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.init(env); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init(env string) error {
	ctx := context.Background()
	var v int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v > 2 {
		return fmt.Errorf("unsupported database schema version %d", v)
	}
	if v == 0 {
		if err := s.migrate(ctx, 1, migration1+"; INSERT INTO meta(key,value) VALUES('env','"+strings.ReplaceAll(env, "'", "''")+"')"); err != nil {
			return err
		}
	}
	var have string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='env'`).Scan(&have); err != nil {
		return fmt.Errorf("read db env: %w", err)
	}
	if have != env {
		return fmt.Errorf("database was created for env %q, refusing to open it for env %q", have, env)
	}
	if v < 2 {
		if err := s.migrate(ctx, 2, migration2); err != nil {
			return err
		}
	}
	// A row still reserved belongs to a process that died mid-call: the draft
	// may or may not exist at Revolut. It keeps counting until resolved.
	if _, err := s.db.ExecContext(ctx, `UPDATE drafts SET status='unknown' WHERE status='reserved'`); err != nil {
		return fmt.Errorf("recover reserved drafts: %w", err)
	}
	return nil
}

func (s *Store) migrate(ctx context.Context, version int, ddl string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Upsert(ctx context.Context, txs []Tx) (inserted, updated int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	for _, t := range txs {
		row := [...]any{t.ID, t.AccountID, t.Type, t.State, fmtTS(t.CreatedAt), t.Amount.String(),
			t.Currency, t.Fee.String(), t.Merchant, t.Reference, t.Counterparty}
		var old [len(row)]string
		dst := make([]any, len(old))
		for i := range old {
			dst[i] = &old[i]
		}
		qerr := tx.QueryRowContext(ctx, `SELECT id,account_id,type,state,created_at,amount,currency,fee,merchant,reference,counterparty
			FROM transactions WHERE id=? AND account_id=?`, t.ID, t.AccountID).Scan(dst...)
		switch {
		case errors.Is(qerr, sql.ErrNoRows):
			inserted++
		case qerr != nil:
			return 0, 0, fmt.Errorf("lookup transaction: %w", qerr)
		default:
			same := true
			for i := range old {
				if old[i] != row[i].(string) {
					same = false
				}
			}
			if same {
				continue
			}
			updated++
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO transactions
			(id,account_id,type,state,created_at,amount,currency,fee,merchant,reference,counterparty)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`, row[:]...); err != nil {
			return 0, 0, fmt.Errorf("write transaction: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit: %w", err)
	}
	return inserted, updated, nil
}

func (s *Store) Query(ctx context.Context, q Query) ([]Tx, error) {
	var where []string
	var args []any
	if !q.From.IsZero() {
		where = append(where, "created_at >= ?")
		args = append(args, fmtTS(q.From))
	}
	if !q.To.IsZero() {
		where = append(where, "created_at < ?")
		args = append(args, fmtTS(q.To))
	}
	if q.AccountID != "" {
		where = append(where, "account_id = ?")
		args = append(args, q.AccountID)
	}
	if len(q.States) > 0 {
		where = append(where, "state IN (?"+strings.Repeat(",?", len(q.States)-1)+")")
		for _, st := range q.States {
			args = append(args, st)
		}
	}
	sqlq := `SELECT id,account_id,type,state,created_at,amount,currency,fee,merchant,reference,counterparty FROM transactions`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	sqlq += " ORDER BY created_at DESC, id, account_id"
	rows, err := s.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, fmt.Errorf("query transactions: %w", err)
	}
	defer rows.Close()
	var out []Tx
	for rows.Next() {
		var t Tx
		var created, amt, fee string
		if err := rows.Scan(&t.ID, &t.AccountID, &t.Type, &t.State, &created, &amt, &t.Currency, &fee,
			&t.Merchant, &t.Reference, &t.Counterparty); err != nil {
			return nil, fmt.Errorf("scan transaction: %w", err)
		}
		if t.CreatedAt, err = time.Parse(tsFormat, created); err != nil {
			return nil, fmt.Errorf("parse created_at: %w", err)
		}
		if t.Amount, err = decimal.NewFromString(amt); err != nil {
			return nil, fmt.Errorf("parse amount: %w", err)
		}
		if t.Fee, err = decimal.NewFromString(fee); err != nil {
			return nil, fmt.Errorf("parse fee: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SyncedThrough(ctx context.Context, accountID string) (time.Time, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT synced_through FROM sync_state WHERE account_id=?`, accountID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read sync state: %w", err)
	}
	t, err := time.Parse(tsFormat, v)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse sync state: %w", err)
	}
	return t, true, nil
}

func (s *Store) SetSyncedThrough(ctx context.Context, accountID string, t time.Time) error {
	if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO sync_state(account_id,synced_through) VALUES(?,?)`,
		accountID, fmtTS(t)); err != nil {
		return fmt.Errorf("write sync state: %w", err)
	}
	return nil
}

// OldestPending returns the created_at of the oldest pending row of the account.
func (s *Store) OldestPending(ctx context.Context, accountID string) (time.Time, bool, error) {
	var v sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(created_at) FROM transactions WHERE account_id=? AND state='pending'`, accountID).Scan(&v); err != nil {
		return time.Time{}, false, fmt.Errorf("read oldest pending: %w", err)
	}
	if !v.Valid {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(tsFormat, v.String)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse oldest pending: %w", err)
	}
	return t, true, nil
}
