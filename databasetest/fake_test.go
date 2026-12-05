package databasetest

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/query"
)

func TestFake_ZeroValueDefaults(t *testing.T) {
	var f Fake
	ctx := context.Background()

	rows, err := f.Query(ctx, "SELECT 1")
	if err != nil || rows.Next() {
		t.Fatalf("Query should return no rows, got err=%v", err)
	}
	if err := f.QueryRow(ctx, "SELECT 1").Scan(new(int)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("QueryRow should return sql.ErrNoRows, got %v", err)
	}
	if res, err := f.Exec(ctx, "DELETE"); err != nil {
		t.Fatal(err)
	} else if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("RowsAffected = %d", n)
	}
	if f.DriverName() != "postgres" || f.Dialect() == nil {
		t.Fatal("defaults to the postgres dialect")
	}
	if len(f.Calls()) != 3 {
		t.Fatalf("calls = %+v", f.Calls())
	}
}

func TestFake_ScriptedRowsWorkWithTheQueryBuilder(t *testing.T) {
	f := &Fake{
		QueryFunc: func(_ context.Context, _ string, args []any) (database.Rows, error) {
			return NewRows([]any{"a1", int64(3), nil}, []any{"a2", int64(4), "x"}), nil
		},
	}
	q, args, err := query.New(f.Dialect()).Select("id", "n", "label").From("t").Where(query.Eq("id", "a1")).Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id string
		var n int
		var label *string
		if err := rows.Scan(&id, &n, &label); err != nil {
			t.Fatal(err)
		}
		if label != nil {
			id += *label
		}
		got = append(got, id)
	}
	if len(got) != 2 || got[0] != "a1" || got[1] != "a2x" {
		t.Fatalf("got %v", got)
	}
	if c := f.Calls()[0]; c.Method != "Query" || c.Args[0] != "a1" {
		t.Fatalf("call not recorded: %+v", c)
	}
}

func TestFake_ScanRejectsMismatches(t *testing.T) {
	var s string
	if err := NewRow(1).Scan(&s); err == nil {
		t.Fatal("an int must not scan into a string")
	}
	if err := NewRow(1, 2).Scan(&s); err == nil {
		t.Fatal("column count mismatch must fail")
	}
	var ns sql.NullString
	if err := NewRow("v").Scan(&ns); err != nil || ns.String != "v" {
		t.Fatalf("sql.Scanner targets: %v %+v", err, ns)
	}
}

func TestFake_TransactionsGoThroughTheFake(t *testing.T) {
	f := &Fake{ExecFunc: func(context.Context, string, []any) (database.Result, error) {
		return Result{Affected: 2}, nil
	}}
	tx, _ := f.Begin(context.Background())
	res, _ := tx.Exec(context.Background(), "UPDATE")
	if n, _ := res.RowsAffected(); n != 2 || len(f.Calls()) != 1 {
		t.Fatalf("tx did not delegate: n=%d calls=%v", n, f.Calls())
	}
}

type scannerID [2]byte

func (s *scannerID) Scan(v any) error { return errors.New("only strings") }

func TestFake_SameTypeBeatsScanner(t *testing.T) {
	var got scannerID
	if err := NewRow(scannerID{1, 2}).Scan(&got); err != nil || got != (scannerID{1, 2}) {
		t.Fatalf("a value of the target type must be stored directly: %v %v", err, got)
	}
}
