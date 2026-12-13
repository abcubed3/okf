package harvester

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
)

type fakeSchemaProvider struct {
	tables []TableMetadata
	cols   map[string][]ColumnMetadata
	fks    []ForeignKeyMetadata
	dbType string
}

func (f *fakeSchemaProvider) GetTables(ctx context.Context) ([]TableMetadata, error) {
	return f.tables, nil
}

func (f *fakeSchemaProvider) GetColumns(ctx context.Context, tableName string) ([]ColumnMetadata, error) {
	return f.cols[tableName], nil
}

func (f *fakeSchemaProvider) GetForeignKeys(ctx context.Context) ([]ForeignKeyMetadata, error) {
	return f.fks, nil
}

func (f *fakeSchemaProvider) TypeString() string {
	return f.dbType
}

func TestDBHarvester(t *testing.T) {
	provider := &fakeSchemaProvider{
		dbType: "PostgreSQL",
		tables: []TableMetadata{
			{Name: "users", Description: "User accounts table."},
			{Name: "orders", Description: "Customer orders table."},
		},
		cols: map[string][]ColumnMetadata{
			"users": {
				{Name: "id", DataType: "integer", IsNullable: false, DefaultVal: "nextval('users_id_seq')", Description: "Primary key ID"},
				{Name: "email", DataType: "character varying", IsNullable: false, DefaultVal: "", Description: "Unique email"},
			},
			"orders": {
				{Name: "id", DataType: "integer", IsNullable: false, DefaultVal: "", Description: "Order ID"},
				{Name: "user_id", DataType: "integer", IsNullable: true, DefaultVal: "NULL", Description: "References users table"},
			},
		},
		fks: []ForeignKeyMetadata{
			{
				TableName:         "orders",
				ColumnName:        "user_id",
				ForeignTableName:  "users",
				ForeignColumnName: "id",
			},
		},
	}

	harvester := NewDBHarvester(provider)
	concepts, err := harvester.Harvest(context.Background())
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}

	if len(concepts) != 2 {
		t.Fatalf("expected 2 concepts, got %d", len(concepts))
	}

	// Validate "users" concept
	var usersConcept *bundle.Concept
	var ordersConcept *bundle.Concept
	for _, c := range concepts {
		switch c.ID {
		case "tables/users":
			usersConcept = c
		case "tables/orders":
			ordersConcept = c
		}
	}

	if usersConcept == nil {
		t.Fatal("users concept not found")
	}
	if ordersConcept == nil {
		t.Fatal("orders concept not found")
	}

	// Check frontmatter
	if usersConcept.Frontmatter.Type != "PostgreSQL Table" {
		t.Errorf("expected type 'PostgreSQL Table', got %q", usersConcept.Frontmatter.Type)
	}
	if usersConcept.Frontmatter.Title != "users Table" {
		t.Errorf("expected title 'users Table', got %q", usersConcept.Frontmatter.Title)
	}
	if usersConcept.Frontmatter.Desc != "User accounts table." {
		t.Errorf("expected desc 'User accounts table.', got %q", usersConcept.Frontmatter.Desc)
	}

	// Check body details
	if !strings.Contains(usersConcept.Body, "## Schema") {
		t.Error("users concept body missing Schema section")
	}
	if !strings.Contains(usersConcept.Body, "email | character varying | NO") {
		t.Error("users concept body missing column email info")
	}
	if !strings.Contains(usersConcept.Body, "Referenced by [orders Table](orders.md) via `user_id`") {
		t.Error("users concept body missing relationship back-reference link")
	}

	// Validate "orders" concept
	if ordersConcept.Frontmatter.Type != "PostgreSQL Table" {
		t.Errorf("expected type 'PostgreSQL Table', got %q", ordersConcept.Frontmatter.Type)
	}
	if !strings.Contains(ordersConcept.Body, "Column `user_id` references [users Table](users.md) via `id`") {
		t.Error("orders concept body missing outgoing foreign key relationship description")
	}
}

type fakeBulkSchemaProvider struct {
	fakeSchemaProvider
	getTablesCalls     atomic.Int64
	getColumnsCalls    atomic.Int64
	getAllColumnsCalls atomic.Int64
	getFKCalls         atomic.Int64
	bulkErr            error
	queryLatency       time.Duration
}

func (f *fakeBulkSchemaProvider) GetTables(ctx context.Context) ([]TableMetadata, error) {
	f.getTablesCalls.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.tables, nil
}

func (f *fakeBulkSchemaProvider) GetColumns(ctx context.Context, tableName string) ([]ColumnMetadata, error) {
	f.getColumnsCalls.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.cols[tableName], nil
}

func (f *fakeBulkSchemaProvider) GetForeignKeys(ctx context.Context) ([]ForeignKeyMetadata, error) {
	f.getFKCalls.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.fks, nil
}

func (f *fakeBulkSchemaProvider) GetAllColumns(ctx context.Context) (map[string][]ColumnMetadata, error) {
	f.getAllColumnsCalls.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	if f.bulkErr != nil {
		return nil, f.bulkErr
	}
	return f.cols, nil
}

type latencySequentialProvider struct {
	fakeSchemaProvider
	queryCount   atomic.Int64
	queryLatency time.Duration
}

func (f *latencySequentialProvider) GetTables(ctx context.Context) ([]TableMetadata, error) {
	f.queryCount.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.tables, nil
}

func (f *latencySequentialProvider) GetColumns(ctx context.Context, tableName string) ([]ColumnMetadata, error) {
	f.queryCount.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.cols[tableName], nil
}

func (f *latencySequentialProvider) GetForeignKeys(ctx context.Context) ([]ForeignKeyMetadata, error) {
	f.queryCount.Add(1)
	if f.queryLatency > 0 {
		time.Sleep(f.queryLatency)
	}
	return f.fks, nil
}

func TestDBHarvesterBulkProvider(t *testing.T) {
	base := fakeSchemaProvider{
		dbType: "PostgreSQL",
		tables: []TableMetadata{
			{Name: "users", Description: "User accounts table."},
			{Name: "orders", Description: "Customer orders table."},
		},
		cols: map[string][]ColumnMetadata{
			"users": {
				{Name: "id", DataType: "integer", IsNullable: false, DefaultVal: "nextval('users_id_seq')", Description: "Primary key ID"},
				{Name: "email", DataType: "character varying", IsNullable: false, DefaultVal: "", Description: "Unique email"},
			},
			"orders": {
				{Name: "id", DataType: "integer", IsNullable: false, DefaultVal: "", Description: "Order ID"},
				{Name: "user_id", DataType: "integer", IsNullable: true, DefaultVal: "NULL", Description: "References users table"},
			},
		},
		fks: []ForeignKeyMetadata{
			{
				TableName:         "orders",
				ColumnName:        "user_id",
				ForeignTableName:  "users",
				ForeignColumnName: "id",
			},
		},
	}

	seqConcepts, err := NewDBHarvester(&base).Harvest(context.Background())
	if err != nil {
		t.Fatalf("sequential Harvest failed: %v", err)
	}

	bulkProvider := &fakeBulkSchemaProvider{fakeSchemaProvider: base}
	bulkConcepts, err := NewDBHarvester(bulkProvider).Harvest(context.Background())
	if err != nil {
		t.Fatalf("bulk Harvest failed: %v", err)
	}

	if got := bulkProvider.getAllColumnsCalls.Load(); got != 1 {
		t.Fatalf("expected GetAllColumns to be called once, got %d", got)
	}
	if got := bulkProvider.getColumnsCalls.Load(); got != 0 {
		t.Fatalf("expected GetColumns to be called 0 times, got %d", got)
	}

	if len(bulkConcepts) != len(seqConcepts) {
		t.Fatalf("expected %d concepts, got %d", len(seqConcepts), len(bulkConcepts))
	}

	// Compare every concept field (normalizing the Generated.At timestamp).
	for i := range seqConcepts {
		want := *seqConcepts[i]
		got := *bulkConcepts[i]
		if want.Frontmatter.Generated != nil && got.Frontmatter.Generated != nil {
			wantGen := *want.Frontmatter.Generated
			gotGen := *got.Frontmatter.Generated
			wantGen.At = ""
			gotGen.At = ""
			want.Frontmatter.Generated = &wantGen
			got.Frontmatter.Generated = &gotGen
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("concept %d differs between sequential and bulk paths:\ngot:  %+v\nwant: %+v", i, got, want)
		}
	}
}

func TestDBHarvesterZeroTablesSkipsBulkColumns(t *testing.T) {
	bulkProvider := &fakeBulkSchemaProvider{
		fakeSchemaProvider: fakeSchemaProvider{
			dbType: "PostgreSQL",
			tables: nil,
		},
	}

	concepts, err := NewDBHarvester(bulkProvider).Harvest(context.Background())
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}
	if len(concepts) != 0 {
		t.Fatalf("expected 0 concepts, got %d", len(concepts))
	}
	if got := bulkProvider.getAllColumnsCalls.Load(); got != 0 {
		t.Fatalf("expected GetAllColumns not to be called when 0 tables, got %d", got)
	}
	if got := bulkProvider.getColumnsCalls.Load(); got != 0 {
		t.Fatalf("expected GetColumns not to be called when 0 tables, got %d", got)
	}
}

func TestDBHarvesterBulkProviderError(t *testing.T) {
	bulkProvider := &fakeBulkSchemaProvider{
		fakeSchemaProvider: fakeSchemaProvider{
			dbType: "PostgreSQL",
			tables: []TableMetadata{{Name: "users"}},
		},
		bulkErr: errors.New("boom"),
	}

	_, err := NewDBHarvester(bulkProvider).Harvest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected error containing 'boom', got %v", err)
	}
}

func buildFixtureSchema(numTables int) fakeSchemaProvider {
	tables := make([]TableMetadata, numTables)
	cols := make(map[string][]ColumnMetadata, numTables)
	for i := 0; i < numTables; i++ {
		name := fmt.Sprintf("table_%03d", i)
		tables[i] = TableMetadata{Name: name, Description: "Benchmark table"}
		cols[name] = []ColumnMetadata{
			{Name: "id", DataType: "integer", IsNullable: false, DefaultVal: "0", Description: "PK"},
			{Name: "value", DataType: "text", IsNullable: true, DefaultVal: "", Description: "Payload"},
		}
	}
	return fakeSchemaProvider{
		dbType: "PostgreSQL",
		tables: tables,
		cols:   cols,
	}
}

func BenchmarkDBHarvester(b *testing.B) {
	const numTables = 100
	const latency = time.Millisecond
	fixture := buildFixtureSchema(numTables)

	b.Run("Sequential_100Tables", func(b *testing.B) {
		provider := &latencySequentialProvider{
			fakeSchemaProvider: fixture,
			queryLatency:       latency,
		}
		h := NewDBHarvester(provider)
		ctx := context.Background()

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			concepts, err := h.Harvest(ctx)
			if err != nil {
				b.Fatalf("Harvest failed: %v", err)
			}
			if len(concepts) != numTables {
				b.Fatalf("expected %d concepts, got %d", numTables, len(concepts))
			}
		}
		b.StopTimer()
		b.ReportMetric(float64(provider.queryCount.Load())/float64(b.N), "queries/op")
	})

	b.Run("Bulk_100Tables", func(b *testing.B) {
		provider := &fakeBulkSchemaProvider{
			fakeSchemaProvider: fixture,
			queryLatency:       latency,
		}
		h := NewDBHarvester(provider)
		ctx := context.Background()

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			concepts, err := h.Harvest(ctx)
			if err != nil {
				b.Fatalf("Harvest failed: %v", err)
			}
			if len(concepts) != numTables {
				b.Fatalf("expected %d concepts, got %d", numTables, len(concepts))
			}
		}
		b.StopTimer()
		totalQueries := provider.getTablesCalls.Load() + provider.getFKCalls.Load() +
			provider.getAllColumnsCalls.Load() + provider.getColumnsCalls.Load()
		b.ReportMetric(float64(totalQueries)/float64(b.N), "queries/op")
	})
}
