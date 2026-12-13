package harvester

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
)

var _ BulkColumnProvider = (*PostgresProvider)(nil)

type mockPostgresConnector struct {
	queryCount atomic.Int64
	numTables  int
}

func (c *mockPostgresConnector) Connect(ctx context.Context) (driver.Conn, error) {
	return &mockPostgresConn{connector: c}, nil
}

func (c *mockPostgresConnector) Driver() driver.Driver { return nil }

type mockPostgresConn struct {
	connector *mockPostgresConnector
}

func (c *mockPostgresConn) Prepare(query string) (driver.Stmt, error) {
	return &mockPostgresStmt{connector: c.connector, query: query}, nil
}

func (c *mockPostgresConn) Close() error              { return nil }
func (c *mockPostgresConn) Begin() (driver.Tx, error) { return nil, nil }

type mockPostgresStmt struct {
	connector *mockPostgresConnector
	query     string
}

func (s *mockPostgresStmt) Close() error                                    { return nil }
func (s *mockPostgresStmt) NumInput() int                                   { return -1 }
func (s *mockPostgresStmt) Exec(args []driver.Value) (driver.Result, error) { return nil, nil }

func (s *mockPostgresStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.connector.queryCount.Add(1)
	q := strings.ToLower(s.query)
	switch {
	case strings.Contains(q, "information_schema.tables"):
		rows := make([][]driver.Value, 0, s.connector.numTables)
		for i := 0; i < s.connector.numTables; i++ {
			rows = append(rows, []driver.Value{
				fmt.Sprintf("table_%02d", i),
				fmt.Sprintf("Postgres table %d", i),
			})
		}
		return &sliceRows{cols: []string{"table_name", "description"}, rows: rows}, nil

	case strings.Contains(q, "information_schema.columns") && strings.Contains(q, "cols.table_name = $2"):
		tableName := fmt.Sprint(args[1])
		return &sliceRows{
			cols: []string{"column_name", "data_type", "is_nullable", "column_default", "description"},
			rows: [][]driver.Value{
				{"id", "integer", "NO", "nextval('seq')", "PK for " + tableName},
				{"name", "text", "YES", "", "Name column"},
			},
		}, nil

	case strings.Contains(q, "information_schema.columns"):
		rows := make([][]driver.Value, 0, s.connector.numTables*2)
		for i := 0; i < s.connector.numTables; i++ {
			tbl := fmt.Sprintf("table_%02d", i)
			rows = append(rows,
				[]driver.Value{tbl, "id", "integer", "NO", "nextval('seq')", "PK for " + tbl},
				[]driver.Value{tbl, "name", "text", "YES", "", "Name column"},
			)
		}
		return &sliceRows{
			cols: []string{"table_name", "column_name", "data_type", "is_nullable", "column_default", "description"},
			rows: rows,
		}, nil

	case strings.Contains(q, "information_schema.table_constraints"):
		return &sliceRows{
			cols: []string{"table_name", "column_name", "foreign_table_name", "foreign_column_name"},
			rows: [][]driver.Value{
				{"table_01", "table_00_id", "table_00", "id"},
			},
		}, nil
	}

	return &sliceRows{}, nil
}

type sliceRows struct {
	cols   []string
	rows   [][]driver.Value
	cursor int
}

func (r *sliceRows) Columns() []string { return r.cols }
func (r *sliceRows) Close() error      { return nil }
func (r *sliceRows) Next(dest []driver.Value) error {
	if r.cursor >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.cursor])
	r.cursor++
	return nil
}

func TestPostgresProviderBulkHarvestQueryCount(t *testing.T) {
	conn := &mockPostgresConnector{numTables: 20}
	db := sql.OpenDB(conn)
	defer db.Close()

	provider := NewPostgresProvider(db, "public")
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

	if !strings.Contains(concepts[0].Body, "| id | integer | NO | nextval('seq') | PK for table_00 |") {
		t.Errorf("unexpected first table concept body:\n%s", concepts[0].Body)
	}
	if !strings.Contains(concepts[0].Body, "| name | text | YES | NULL | Name column |") {
		t.Errorf("missing nullable column in first table concept body:\n%s", concepts[0].Body)
	}
	if !strings.Contains(concepts[0].Body, "Referenced by [table_01 Table](table_01.md) via `table_00_id`") {
		t.Errorf("missing incoming FK in table_00 body:\n%s", concepts[0].Body)
	}

	// Verify direct GetColumns still works.
	cols, err := provider.GetColumns(context.Background(), "table_00")
	if err != nil {
		t.Fatalf("GetColumns failed: %v", err)
	}
	if len(cols) != 2 || cols[0].Name != "id" || cols[0].IsNullable || !cols[1].IsNullable {
		t.Fatalf("unexpected GetColumns result: %+v", cols)
	}
}
