package harvester

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

var _ BulkColumnProvider = (*SpannerProvider)(nil)

type mockSpannerConnector struct {
	queryCount atomic.Int64
	numTables  int
}

func (c *mockSpannerConnector) Connect(ctx context.Context) (driver.Conn, error) {
	return &mockSpannerConn{connector: c}, nil
}

func (c *mockSpannerConnector) Driver() driver.Driver { return nil }

type mockSpannerConn struct {
	connector *mockSpannerConnector
}

func (c *mockSpannerConn) Prepare(query string) (driver.Stmt, error) {
	return &mockSpannerStmt{connector: c.connector, query: query}, nil
}

func (c *mockSpannerConn) Close() error              { return nil }
func (c *mockSpannerConn) Begin() (driver.Tx, error) { return nil, nil }

type mockSpannerStmt struct {
	connector *mockSpannerConnector
	query     string
}

func (s *mockSpannerStmt) Close() error                                    { return nil }
func (s *mockSpannerStmt) NumInput() int                                   { return -1 }
func (s *mockSpannerStmt) Exec(args []driver.Value) (driver.Result, error) { return nil, nil }

func (s *mockSpannerStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.queryInternal(nil)
}

func (s *mockSpannerStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.queryInternal(args)
}

func (s *mockSpannerStmt) queryInternal(args []driver.NamedValue) (driver.Rows, error) {
	s.connector.queryCount.Add(1)
	q := strings.ToLower(s.query)
	switch {
	case strings.Contains(q, "information_schema.tables"):
		rows := make([][]driver.Value, 0, s.connector.numTables)
		for i := 0; i < s.connector.numTables; i++ {
			parent := ""
			if i == 1 {
				parent = "table_00"
			}
			rows = append(rows, []driver.Value{fmt.Sprintf("table_%02d", i), parent})
		}
		return &sliceRows{cols: []string{"table_name", "parent_table"}, rows: rows}, nil

	case strings.Contains(q, "information_schema.columns") && strings.Contains(q, "table_name = @tablename"):
		return &sliceRows{
			cols: []string{"column_name", "spanner_type", "is_nullable", "column_default"},
			rows: [][]driver.Value{
				{"id", "INT64", "NO", ""},
				{"title", "STRING(MAX)", "YES", "'untitled'"},
			},
		}, nil

	case strings.Contains(q, "information_schema.columns"):
		rows := make([][]driver.Value, 0, s.connector.numTables*2)
		for i := 0; i < s.connector.numTables; i++ {
			tbl := fmt.Sprintf("table_%02d", i)
			rows = append(rows,
				[]driver.Value{tbl, "id", "INT64", "NO", ""},
				[]driver.Value{tbl, "title", "STRING(MAX)", "YES", "'untitled'"},
			)
		}
		return &sliceRows{
			cols: []string{"table_name", "column_name", "spanner_type", "is_nullable", "column_default"},
			rows: rows,
		}, nil

	case strings.Contains(q, "information_schema.referential_constraints"):
		return &sliceRows{
			cols: []string{"table_name", "column_name", "foreign_table_name", "foreign_column_name"},
			rows: [][]driver.Value{
				{"table_02", "parent_id", "table_00", "id"},
			},
		}, nil
	}

	return &sliceRows{}, nil
}

func TestSpannerProviderBulkHarvestQueryCount(t *testing.T) {
	conn := &mockSpannerConnector{numTables: 20}
	db := sql.OpenDB(conn)
	defer db.Close()

	provider := NewSpannerProvider(db)
	h := NewDBHarvester(provider)

	concepts, err := h.Harvest(context.Background())
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}
	if len(concepts) != 20 {
		t.Fatalf("expected 20 concepts, got %d", len(concepts))
	}
	if got := conn.queryCount.Load(); got != 3 {
		t.Fatalf("expected exactly 3 SQL queries for 20 tables, got %d", got)
	}

	if !strings.Contains(concepts[0].Body, "| id | INT64 | NO | NULL | - |") {
		t.Errorf("unexpected first table concept body:\n%s", concepts[0].Body)
	}
	if !strings.Contains(concepts[0].Body, "| title | STRING(MAX) | YES | 'untitled' | - |") {
		t.Errorf("missing nullable column with default in table_00 body:\n%s", concepts[0].Body)
	}
	if !strings.Contains(concepts[1].Body, "Interleaved parent table: table_00.") {
		t.Errorf("missing interleaved parent table description in table_01 body:\n%s", concepts[1].Body)
	}

	// Verify direct GetColumns still works.
	cols, err := provider.GetColumns(context.Background(), "table_00")
	if err != nil {
		t.Fatalf("GetColumns failed: %v", err)
	}
	if len(cols) != 2 || cols[0].DataType != "INT64" || cols[0].IsNullable || !cols[1].IsNullable {
		t.Fatalf("unexpected GetColumns result: %+v", cols)
	}
}
