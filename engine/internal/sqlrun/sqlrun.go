package sqlrun

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB runs scenario SQL against the app database.
type DB struct{ pool *pgxpool.Pool }

// Open connects to the app database.
func Open(ctx context.Context, dsn string) (*DB, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect to target.db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to target.db: %w", err)
	}
	return &DB{pool: pool}, nil
}

func (d *DB) Close() { d.pool.Close() }

// Rows is a query result: column names and rows (values as returned by pgx).
type Rows struct {
	Columns []string
	Values  [][]any
}

// Maps converts rows to column->value maps, at most limit rows (limit <= 0 means all).
func (r Rows) Maps(limit int) []map[string]any {
	n := len(r.Values)
	if limit > 0 && n > limit {
		n = limit
	}
	out := make([]map[string]any, n)
	for i := 0; i < n; i++ {
		m := make(map[string]any, len(r.Columns))
		for j, c := range r.Columns {
			m[c] = r.Values[i][j]
		}
		out[i] = m
	}
	return out
}

// Fingerprint is a stable text form of the result (used to detect "nothing changed" while settling).
func (r Rows) Fingerprint() string {
	var b strings.Builder
	for _, row := range r.Values {
		fmt.Fprintf(&b, "%v\n", row)
	}
	return b.String()
}

func collect(rows pgx.Rows) (Rows, error) {
	defer rows.Close()
	var out Rows
	for _, f := range rows.FieldDescriptions() {
		out.Columns = append(out.Columns, f.Name)
	}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return out, err
		}
		out.Values = append(out.Values, vals)
	}
	return out, rows.Err()
}

// Exec runs one statement with named parameters (fixtures and lookups; may write). Returns rows if any.
func (d *DB) Exec(ctx context.Context, q string, vars map[string]any) (Rows, error) {
	sql, args, err := Bind(q, vars)
	if err != nil {
		return Rows{}, err
	}
	rows, err := d.pool.Query(ctx, sql, args...)
	if err != nil {
		return Rows{}, err
	}
	return collect(rows)
}

// ReadOnly runs fn inside one REPEATABLE READ, READ ONLY transaction, so every query sees the same snapshot and
// none can modify the app's data.
func (d *DB) ReadOnly(ctx context.Context, fn func(q Querier) error) error {
	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only; nothing to commit
	return fn(Querier{tx: tx})
}

// Querier runs read-only queries inside a ReadOnly transaction.
type Querier struct{ tx pgx.Tx }

func (q Querier) Query(ctx context.Context, sqlText string, vars map[string]any) (Rows, error) {
	sql, args, err := Bind(sqlText, vars)
	if err != nil {
		return Rows{}, err
	}
	rows, err := q.tx.Query(ctx, sql, args...)
	if err != nil {
		return Rows{}, err
	}
	return collect(rows)
}
