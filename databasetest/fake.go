// Package databasetest provides an in-memory database.Database for unit
// tests that need a database value but not a database server.
package databasetest

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync"

	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/database/postgres"
)

// Call records one statement the code under test sent.
type Call struct {
	Method string // "Query", "QueryRow" or "Exec"
	Query  string
	Args   []any
}

// Fake implements database.Database. Its zero value is usable: queries return
// no rows, QueryRow returns sql.ErrNoRows, Exec affects nothing, and the
// dialect is PostgreSQL. Set the function fields to script answers.
type Fake struct {
	DialectValue database.Dialect
	Driver       string
	PingErr      error
	Inspector    database.SchemaIntrospector

	QueryFunc    func(ctx context.Context, query string, args []any) (database.Rows, error)
	QueryRowFunc func(ctx context.Context, query string, args []any) database.Row
	ExecFunc     func(ctx context.Context, query string, args []any) (database.Result, error)

	mu    sync.Mutex
	calls []Call
	pings int
}

var _ database.Database = (*Fake)(nil)

// Calls returns a copy of the statements sent so far, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

func (f *Fake) record(method, query string, args []any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{Method: method, Query: query, Args: args})
}

func (f *Fake) Connect(context.Context, string) error { return nil }
func (f *Fake) Close() error                          { return nil }

// Ping returns PingErr and counts the call; see Pings.
func (f *Fake) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pings++
	return f.PingErr
}

// Pings returns how many times Ping was called.
func (f *Fake) Pings() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pings
}

func (f *Fake) Query(ctx context.Context, query string, args ...any) (database.Rows, error) {
	f.record("Query", query, args)
	if f.QueryFunc != nil {
		return f.QueryFunc(ctx, query, args)
	}
	return NewRows(), nil
}

func (f *Fake) QueryRow(ctx context.Context, query string, args ...any) database.Row {
	f.record("QueryRow", query, args)
	if f.QueryRowFunc != nil {
		return f.QueryRowFunc(ctx, query, args)
	}
	return ErrRow(sql.ErrNoRows)
}

func (f *Fake) Exec(ctx context.Context, query string, args ...any) (database.Result, error) {
	f.record("Exec", query, args)
	if f.ExecFunc != nil {
		return f.ExecFunc(ctx, query, args)
	}
	return Result{}, nil
}

// Begin returns a transaction that sends its statements through f.
func (f *Fake) Begin(context.Context) (database.Tx, error) { return &tx{f: f}, nil }

func (f *Fake) Dialect() database.Dialect {
	if f.DialectValue != nil {
		return f.DialectValue
	}
	return &postgres.PostgresDialect{}
}

func (f *Fake) DriverName() string {
	if f.Driver != "" {
		return f.Driver
	}
	return "postgres"
}

func (f *Fake) Introspector() database.SchemaIntrospector { return f.Inspector }

type tx struct{ f *Fake }

func (t *tx) Query(ctx context.Context, q string, args ...any) (database.Rows, error) {
	return t.f.Query(ctx, q, args...)
}
func (t *tx) QueryRow(ctx context.Context, q string, args ...any) database.Row {
	return t.f.QueryRow(ctx, q, args...)
}
func (t *tx) Exec(ctx context.Context, q string, args ...any) (database.Result, error) {
	return t.f.Exec(ctx, q, args...)
}
func (t *tx) Commit(context.Context) error   { return nil }
func (t *tx) Rollback(context.Context) error { return nil }

// Result is a database.Result with fixed values.
type Result struct {
	LastID   int64
	Affected int64
}

func (r Result) LastInsertId() (int64, error) { return r.LastID, nil }
func (r Result) RowsAffected() (int64, error) { return r.Affected, nil }

// Rows is a database.Rows over values held in memory.
type Rows struct {
	data [][]any
	pos  int
	err  error
}

// NewRows returns rows that yield each slice in turn. Scan assigns column i
// to dest[i] with the conversions database/sql would make for an identical
// Go type, a pointer target, or a numeric widening.
func NewRows(rows ...[]any) *Rows { return &Rows{data: rows, pos: -1} }

// ErrRows returns rows whose iteration ends with err.
func ErrRows(err error) *Rows { return &Rows{pos: -1, err: err} }

func (r *Rows) Next() bool {
	if r.pos+1 >= len(r.data) {
		return false
	}
	r.pos++
	return true
}

func (r *Rows) Scan(dest ...any) error {
	if r.pos < 0 || r.pos >= len(r.data) {
		return fmt.Errorf("databasetest: Scan called without a current row")
	}
	return assign(r.data[r.pos], dest)
}

func (r *Rows) Close() error { return nil }
func (r *Rows) Err() error   { return r.err }

// Row is a database.Row holding one set of values or an error.
type Row struct {
	values []any
	err    error
}

// NewRow returns a row that scans values.
func NewRow(values ...any) Row { return Row{values: values} }

// ErrRow returns a row whose Scan fails with err, such as sql.ErrNoRows.
func ErrRow(err error) Row { return Row{err: err} }

func (r Row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assign(r.values, dest)
}

func assign(values, dest []any) error {
	if len(values) != len(dest) {
		return fmt.Errorf("databasetest: row has %d columns, Scan got %d targets", len(values), len(dest))
	}
	for i, v := range values {
		// A value already of the target's type is stored as is, before trying
		// sql.Scanner: uuid.UUID scans strings and bytes but not a UUID.
		if dv := reflect.ValueOf(dest[i]); v != nil && dv.Kind() == reflect.Pointer && !dv.IsNil() &&
			reflect.TypeOf(v).AssignableTo(dv.Elem().Type()) {
			dv.Elem().Set(reflect.ValueOf(v))
			continue
		}
		if s, ok := dest[i].(sql.Scanner); ok {
			if err := s.Scan(v); err != nil {
				return fmt.Errorf("databasetest: column %d: %w", i, err)
			}
			continue
		}
		dv := reflect.ValueOf(dest[i])
		if dv.Kind() != reflect.Pointer || dv.IsNil() {
			return fmt.Errorf("databasetest: Scan target %d is not a non-nil pointer", i)
		}
		if err := set(dv.Elem(), v); err != nil {
			return fmt.Errorf("databasetest: column %d: %w", i, err)
		}
	}
	return nil
}

func set(dst reflect.Value, v any) error {
	if v == nil {
		dst.Set(reflect.Zero(dst.Type()))
		return nil
	}
	src := reflect.ValueOf(v)
	switch {
	case src.Type().AssignableTo(dst.Type()):
		dst.Set(src)
	case dst.Kind() == reflect.Pointer:
		p := reflect.New(dst.Type().Elem())
		if err := set(p.Elem(), v); err != nil {
			return err
		}
		dst.Set(p)
	case src.Type().ConvertibleTo(dst.Type()) && sameFamily(src.Kind(), dst.Kind()):
		dst.Set(src.Convert(dst.Type()))
	default:
		return fmt.Errorf("cannot scan %T into %s", v, dst.Type())
	}
	return nil
}

// sameFamily keeps Convert from turning an int into a one-rune string.
func sameFamily(a, b reflect.Kind) bool {
	family := func(k reflect.Kind) int {
		switch k {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
			return 1
		case reflect.String:
			return 2
		}
		return 3
	}
	return family(a) == family(b) && family(a) != 3 || a == b
}
