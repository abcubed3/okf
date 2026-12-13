package harvester

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Define mock DB structures for testing database schema queries without real MySQL server.
type mockMySQLDriver struct {
	dbName string
}

func (d *mockMySQLDriver) Open(name string) (driver.Conn, error) {
	return &mockMySQLConn{dbName: d.dbName}, nil
}

type mockMySQLConn struct {
	dbName string
}

func (c *mockMySQLConn) Prepare(query string) (driver.Stmt, error) {
	return &mockMySQLStmt{query: query, dbName: c.dbName}, nil
}

func (c *mockMySQLConn) Close() error { return nil }

func (c *mockMySQLConn) Begin() (driver.Tx, error) { return nil, nil }

type mockMySQLStmt struct {
	query  string
	dbName string
}

func (s *mockMySQLStmt) Close() error { return nil }

func (s *mockMySQLStmt) NumInput() int { return -1 }

func (s *mockMySQLStmt) Exec(args []driver.Value) (driver.Result, error) { return nil, nil }

func (s *mockMySQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	return &mockMySQLRows{query: s.query, dbName: s.dbName}, nil
}

type mockMySQLRows struct {
	query  string
	dbName string
	cursor int
}

func (r *mockMySQLRows) Columns() []string {
	if r.query == "SELECT DATABASE()" {
		return []string{"DATABASE()"}
	}
	return []string{}
}

func (r *mockMySQLRows) Close() error { return nil }

func (r *mockMySQLRows) Next(dest []driver.Value) error {
	if r.query == "SELECT DATABASE()" {
		if r.cursor == 0 {
			dest[0] = r.dbName
			r.cursor++
			return nil
		}
	}
	return io.EOF
}

func TestMySQLProviderResolveSchema(t *testing.T) {
	sql.Register("mock_mysql_driver", &mockMySQLDriver{dbName: "auto_detected_db"})
	db, err := sql.Open("mock_mysql_driver", "")
	if err != nil {
		t.Fatalf("failed to open mock db: %v", err)
	}
	defer db.Close()

	t.Run("explicit schema set", func(t *testing.T) {
		p := NewMySQLProvider(db, "my_custom_schema")
		if p.TypeString() != "MySQL" {
			t.Errorf("expected TypeString to be MySQL, got %q", p.TypeString())
		}
		schema, err := p.resolveSchema(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if schema != "my_custom_schema" {
			t.Errorf("expected schema 'my_custom_schema', got %q", schema)
		}
	})

	t.Run("auto-detected schema", func(t *testing.T) {
		p := NewMySQLProvider(db, "")
		schema, err := p.resolveSchema(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if schema != "auto_detected_db" {
			t.Errorf("expected auto-detected schema 'auto_detected_db', got %q", schema)
		}
	})
}

var _ BulkColumnProvider = (*MySQLProvider)(nil)

type mockMySQLConnector struct {
	dbName          string
	numTables       int
	totalQueries    atomic.Int64
	selectDBQueries atomic.Int64
}

func (c *mockMySQLConnector) Connect(ctx context.Context) (driver.Conn, error) {
	return &countingMySQLConn{connector: c}, nil
}

func (c *mockMySQLConnector) Driver() driver.Driver { return nil }

type countingMySQLConn struct {
	connector *mockMySQLConnector
}

func (c *countingMySQLConn) Prepare(query string) (driver.Stmt, error) {
	return &countingMySQLStmt{connector: c.connector, query: query}, nil
}

func (c *countingMySQLConn) Close() error              { return nil }
func (c *countingMySQLConn) Begin() (driver.Tx, error) { return nil, nil }

type countingMySQLStmt struct {
	connector *mockMySQLConnector
	query     string
}

func (s *countingMySQLStmt) Close() error                                    { return nil }
func (s *countingMySQLStmt) NumInput() int                                   { return -1 }
func (s *countingMySQLStmt) Exec(args []driver.Value) (driver.Result, error) { return nil, nil }

func (s *countingMySQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.connector.totalQueries.Add(1)
	q := strings.ToLower(strings.TrimSpace(s.query))
	switch {
	case q == "select database()":
		s.connector.selectDBQueries.Add(1)
		return &sliceRows{
			cols: []string{"DATABASE()"},
			rows: [][]driver.Value{{s.connector.dbName}},
		}, nil

	case strings.Contains(q, "information_schema.tables"):
		rows := make([][]driver.Value, 0, s.connector.numTables)
		for i := 0; i < s.connector.numTables; i++ {
			rows = append(rows, []driver.Value{
				fmt.Sprintf("table_%02d", i),
				fmt.Sprintf("MySQL table %d", i),
			})
		}
		return &sliceRows{cols: []string{"table_name", "description"}, rows: rows}, nil

	case strings.Contains(q, "information_schema.columns") && strings.Contains(q, "and table_name = ?"):
		return &sliceRows{
			cols: []string{"column_name", "column_type", "is_nullable", "column_default", "description"},
			rows: [][]driver.Value{
				{"id", "bigint", "NO", "", "PK"},
				{"email", "varchar(255)", "YES", nil, "Email"},
			},
		}, nil

	case strings.Contains(q, "information_schema.columns"):
		rows := make([][]driver.Value, 0, s.connector.numTables*2)
		for i := 0; i < s.connector.numTables; i++ {
			tbl := fmt.Sprintf("table_%02d", i)
			rows = append(rows,
				[]driver.Value{tbl, "id", "bigint", "NO", "", "PK for " + tbl},
				[]driver.Value{tbl, "email", "varchar(255)", "YES", nil, "Email"},
			)
		}
		return &sliceRows{
			cols: []string{"table_name", "column_name", "column_type", "is_nullable", "column_default", "description"},
			rows: rows,
		}, nil

	case strings.Contains(q, "information_schema.key_column_usage"):
		return &sliceRows{
			cols: []string{"table_name", "column_name", "referenced_table_name", "referenced_column_name"},
			rows: [][]driver.Value{
				{"table_01", "table_00_id", "table_00", "id"},
			},
		}, nil
	}

	return &sliceRows{}, nil
}

func TestMySQLProviderResolveSchemaCached(t *testing.T) {
	conn := &mockMySQLConnector{dbName: "cached_db"}
	db := sql.OpenDB(conn)
	defer db.Close()

	p := NewMySQLProvider(db, "")

	const goroutines = 8
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			schema, err := p.resolveSchema(context.Background())
			if err != nil {
				t.Errorf("resolveSchema failed: %v", err)
				return
			}
			if schema != "cached_db" {
				t.Errorf("expected 'cached_db', got %q", schema)
			}
		}()
	}
	wg.Wait()

	if got := conn.selectDBQueries.Load(); got != 1 {
		t.Fatalf("expected SELECT DATABASE() to execute exactly once, got %d", got)
	}
}

func TestMySQLProviderBulkHarvestQueryCount(t *testing.T) {
	t.Run("explicit schema executes 3 queries for 20 tables", func(t *testing.T) {
		conn := &mockMySQLConnector{dbName: "ignored_db", numTables: 20}
		db := sql.OpenDB(conn)
		defer db.Close()

		provider := NewMySQLProvider(db, "explicit_schema")
		concepts, err := NewDBHarvester(provider).Harvest(context.Background())
		if err != nil {
			t.Fatalf("Harvest failed: %v", err)
		}
		if len(concepts) != 20 {
			t.Fatalf("expected 20 concepts, got %d", len(concepts))
		}
		if got := conn.selectDBQueries.Load(); got != 0 {
			t.Fatalf("expected 0 SELECT DATABASE() queries, got %d", got)
		}
		if got := conn.totalQueries.Load(); got != 3 {
			t.Fatalf("expected 3 SQL queries, got %d", got)
		}
		if !strings.Contains(concepts[0].Body, "| id | bigint | NO | NULL | PK for table_00 |") {
			t.Errorf("unexpected table_00 concept body:\n%s", concepts[0].Body)
		}
		if !strings.Contains(concepts[0].Body, "| email | varchar(255) | YES | NULL | Email |") {
			t.Errorf("missing nullable email column in table_00 concept body:\n%s", concepts[0].Body)
		}
	})

	t.Run("empty schema executes 4 queries for 20 tables", func(t *testing.T) {
		conn := &mockMySQLConnector{dbName: "auto_db", numTables: 20}
		db := sql.OpenDB(conn)
		defer db.Close()

		provider := NewMySQLProvider(db, "")
		concepts, err := NewDBHarvester(provider).Harvest(context.Background())
		if err != nil {
			t.Fatalf("Harvest failed: %v", err)
		}
		if len(concepts) != 20 {
			t.Fatalf("expected 20 concepts, got %d", len(concepts))
		}
		if got := conn.selectDBQueries.Load(); got != 1 {
			t.Fatalf("expected SELECT DATABASE() to run once, got %d", got)
		}
		if got := conn.totalQueries.Load(); got != 4 {
			t.Fatalf("expected 4 SQL queries, got %d", got)
		}
	})
}
