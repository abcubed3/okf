package harvester

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/option"
)

var _ BulkColumnProvider = (*BigQueryProvider)(nil)

func TestParseBigQuerySchema(t *testing.T) {
	schema := bigquery.Schema{
		{
			Name:        "user_id",
			Type:        bigquery.StringFieldType,
			Required:    true,
			Description: "Unique user identifier",
		},
		{
			Name:        "tags",
			Type:        bigquery.StringFieldType,
			Repeated:    true,
			Required:    false,
			Description: "Assigned labels",
		},
		{
			Name:        "score",
			Type:        bigquery.FloatFieldType,
			Required:    false,
			Description: "",
		},
	}

	got := parseBigQuerySchema(schema)
	want := []ColumnMetadata{
		{
			Name:        "user_id",
			DataType:    "STRING",
			IsNullable:  false,
			DefaultVal:  "",
			Description: "Unique user identifier",
		},
		{
			Name:        "tags",
			DataType:    "ARRAY<STRING>",
			IsNullable:  true,
			DefaultVal:  "",
			Description: "Assigned labels",
		},
		{
			Name:        "score",
			DataType:    "FLOAT",
			IsNullable:  true,
			DefaultVal:  "",
			Description: "",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseBigQuerySchema mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func newMockBigQueryServer(t *testing.T) (*httptest.Server, *atomic.Int64, *atomic.Int64) {
	t.Helper()

	var listCalls atomic.Int64
	var metaCalls atomic.Int64

	type bqField struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		Mode        string `json:"mode"`
		Description string `json:"description,omitempty"`
	}
	type bqTableMeta struct {
		Type        string `json:"type"`
		Description string `json:"description,omitempty"`
		Schema      struct {
			Fields []bqField `json:"fields"`
		} `json:"schema"`
	}

	objects := map[string]bqTableMeta{
		"events": {
			Type:        "TABLE",
			Description: "Application events",
			Schema: struct {
				Fields []bqField `json:"fields"`
			}{
				Fields: []bqField{
					{Name: "event_id", Type: "STRING", Mode: "REQUIRED", Description: "Event ID"},
					{Name: "labels", Type: "STRING", Mode: "REPEATED", Description: "Event labels"},
				},
			},
		},
		"users": {
			Type:        "TABLE",
			Description: "User profiles",
			Schema: struct {
				Fields []bqField `json:"fields"`
			}{
				Fields: []bqField{
					{Name: "id", Type: "INTEGER", Mode: "REQUIRED", Description: "User ID"},
					{Name: "email", Type: "STRING", Mode: "NULLABLE", Description: "Email address"},
				},
			},
		},
		"metrics_view": {
			Type:        "VIEW",
			Description: "Derived metrics view",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path

		// List tables: /projects/{project}/datasets/{dataset}/tables
		if strings.HasSuffix(path, "/datasets/analytics/tables") {
			listCalls.Add(1)
			resp := map[string]any{
				"tables": []map[string]any{
					{"tableReference": map[string]string{"projectId": "test-proj", "datasetId": "analytics", "tableId": "events"}},
					{"tableReference": map[string]string{"projectId": "test-proj", "datasetId": "analytics", "tableId": "users"}},
					{"tableReference": map[string]string{"projectId": "test-proj", "datasetId": "analytics", "tableId": "metrics_view"}},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		// Table metadata: /projects/{project}/datasets/{dataset}/tables/{tableID}
		if idx := strings.LastIndex(path, "/datasets/analytics/tables/"); idx >= 0 {
			tableID := path[idx+len("/datasets/analytics/tables/"):]
			meta, ok := objects[tableID]
			if !ok {
				http.NotFound(w, r)
				return
			}
			metaCalls.Add(1)
			_ = json.NewEncoder(w).Encode(meta)
			return
		}

		http.NotFound(w, r)
	}))

	return srv, &listCalls, &metaCalls
}

func TestBigQueryProviderBulkHarvest(t *testing.T) {
	srv, listCalls, metaCalls := newMockBigQueryServer(t)
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")
	h := NewDBHarvester(provider)

	concepts, err := h.Harvest(ctx)
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}

	// 3 objects total (M=3): 2 regular tables + 1 view -> 2 concepts, 1 list + 3 metadata RPCs (no duplicate metadata RPCs).
	if len(concepts) != 2 {
		t.Fatalf("expected 2 concepts for regular tables, got %d", len(concepts))
	}
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected 1 list RPC, got %d", got)
	}
	if got := metaCalls.Load(); got != 3 {
		t.Fatalf("expected 3 metadata RPCs (1 per dataset object, 0 duplicate), got %d", got)
	}

	if !strings.Contains(concepts[0].Body, "| event_id | STRING | NO | NULL | Event ID |") {
		t.Errorf("unexpected events concept body:\n%s", concepts[0].Body)
	}
	if !strings.Contains(concepts[0].Body, "| labels | ARRAY<STRING> | YES | NULL | Event labels |") {
		t.Errorf("missing ARRAY<STRING> column in events concept body:\n%s", concepts[0].Body)
	}

	// Verify GetAllColumns returns a copy without additional RPCs.
	colsMap, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("GetAllColumns failed: %v", err)
	}
	if got := metaCalls.Load(); got != 3 {
		t.Fatalf("expected no extra metadata RPCs on cached GetAllColumns, got %d", got)
	}
	colsMap["events"][0].Name = "mutated"
	delete(colsMap, "users")

	colsMap2, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("second GetAllColumns failed: %v", err)
	}
	if colsMap2["events"][0].Name != "event_id" || len(colsMap2["users"]) != 2 {
		t.Fatalf("mutating returned map corrupted BigQueryProvider cache: %+v", colsMap2)
	}
}

func TestBigQueryProviderGetAllColumnsBeforeGetTables(t *testing.T) {
	srv, listCalls, metaCalls := newMockBigQueryServer(t)
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")
	colsByTable, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("GetAllColumns failed: %v", err)
	}
	if listCalls.Load() != 1 || metaCalls.Load() != 3 {
		t.Fatalf("expected table discovery (1 list + 3 metadata RPCs), got list=%d meta=%d", listCalls.Load(), metaCalls.Load())
	}
	if len(colsByTable) != 2 {
		t.Fatalf("expected 2 regular tables in map, got %d", len(colsByTable))
	}
	if len(colsByTable["events"]) != 2 || colsByTable["events"][1].DataType != "ARRAY<STRING>" {
		t.Fatalf("unexpected columns for events: %+v", colsByTable["events"])
	}
}

type mockBQTableDef struct {
	ID          string
	Type        string
	Description string
	Columns     []struct {
		Name        string
		Type        string
		Mode        string
		Description string
	}
}

type mockBQServerConfig struct {
	tables      []mockBQTableDef
	metaDelay   time.Duration
	failTableID func(tableID string) bool
}

type mockBQServerStats struct {
	listCalls    atomic.Int64
	metaCalls    atomic.Int64
	inFlight     atomic.Int64
	peakInFlight atomic.Int64
}

func newConfigurableMockBigQueryServer(tb testing.TB, cfg mockBQServerConfig) (*httptest.Server, *mockBQServerStats) {
	tb.Helper()

	stats := &mockBQServerStats{}

	type bqField struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		Mode        string `json:"mode"`
		Description string `json:"description,omitempty"`
	}
	type bqTableMeta struct {
		Type        string `json:"type"`
		Description string `json:"description,omitempty"`
		Schema      struct {
			Fields []bqField `json:"fields"`
		} `json:"schema"`
	}

	listEntries := make([]map[string]any, 0, len(cfg.tables))
	metaByID := make(map[string]bqTableMeta, len(cfg.tables))
	for _, tbl := range cfg.tables {
		listEntries = append(listEntries, map[string]any{
			"tableReference": map[string]string{
				"projectId": "test-proj",
				"datasetId": "analytics",
				"tableId":   tbl.ID,
			},
		})
		fields := make([]bqField, 0, len(tbl.Columns))
		for _, col := range tbl.Columns {
			fields = append(fields, bqField{
				Name:        col.Name,
				Type:        col.Type,
				Mode:        col.Mode,
				Description: col.Description,
			})
		}
		metaByID[tbl.ID] = bqTableMeta{
			Type:        tbl.Type,
			Description: tbl.Description,
			Schema: struct {
				Fields []bqField `json:"fields"`
			}{Fields: fields},
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path

		if strings.HasSuffix(path, "/datasets/analytics/tables") {
			stats.listCalls.Add(1)
			resp := map[string]any{"tables": listEntries}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		if idx := strings.LastIndex(path, "/datasets/analytics/tables/"); idx >= 0 {
			tableID := path[idx+len("/datasets/analytics/tables/"):]
			meta, ok := metaByID[tableID]
			if !ok {
				http.NotFound(w, r)
				return
			}

			cur := stats.inFlight.Add(1)
			defer stats.inFlight.Add(-1)
			for {
				peak := stats.peakInFlight.Load()
				if cur <= peak || stats.peakInFlight.CompareAndSwap(peak, cur) {
					break
				}
			}

			stats.metaCalls.Add(1)

			if cfg.failTableID != nil && cfg.failTableID(tableID) {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{
						"code":    http.StatusForbidden,
						"message": fmt.Sprintf("access denied for table %s", tableID),
					},
				})
				return
			}

			if cfg.metaDelay > 0 {
				timer := time.NewTimer(cfg.metaDelay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-r.Context().Done():
					return
				}
			}

			_ = json.NewEncoder(w).Encode(meta)
			return
		}

		http.NotFound(w, r)
	}))

	return srv, stats
}

func makeMockTables(count int) []mockBQTableDef {
	tables := make([]mockBQTableDef, count)
	for i := range count {
		tableType := "TABLE"
		if i%5 == 4 {
			tableType = "VIEW"
		}
		tables[i] = mockBQTableDef{
			ID:          fmt.Sprintf("table_%02d", i),
			Type:        tableType,
			Description: fmt.Sprintf("Description for table_%02d", i),
			Columns: []struct {
				Name        string
				Type        string
				Mode        string
				Description string
			}{
				{Name: "id", Type: "INTEGER", Mode: "REQUIRED", Description: "Primary ID"},
				{Name: "name", Type: "STRING", Mode: "NULLABLE", Description: "Display name"},
			},
		}
	}
	return tables
}

func TestBigQueryProviderGetTablesBoundedConcurrencyAndOrder(t *testing.T) {
	mockTables := makeMockTables(12)
	srv, stats := newConfigurableMockBigQueryServer(t, mockBQServerConfig{
		tables:    mockTables,
		metaDelay: 15 * time.Millisecond,
	})
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	const limit = 4
	provider := NewBigQueryProvider(client, "analytics")
	provider.MetadataConcurrency = limit

	tables, err := provider.GetTables(ctx)
	if err != nil {
		t.Fatalf("GetTables failed: %v", err)
	}

	if peak := stats.peakInFlight.Load(); peak <= 1 {
		t.Fatalf("expected concurrent metadata RPCs (peak > 1), got peak=%d", peak)
	} else if peak > limit {
		t.Fatalf("expected peak in-flight metadata RPCs <= %d, got peak=%d", limit, peak)
	}

	var want []TableMetadata
	for _, tbl := range mockTables {
		if tbl.Type == "TABLE" {
			want = append(want, TableMetadata{
				Name:        tbl.ID,
				Description: tbl.Description,
			})
		}
	}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("GetTables order/content mismatch:\ngot:  %+v\nwant: %+v", tables, want)
	}

	if got := stats.metaCalls.Load(); got != int64(len(mockTables)) {
		t.Fatalf("expected %d metadata RPCs, got %d", len(mockTables), got)
	}

	// Verify cached columns are populated for all regular tables without extra RPCs.
	colsMap, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("GetAllColumns failed: %v", err)
	}
	if got := stats.metaCalls.Load(); got != int64(len(mockTables)) {
		t.Fatalf("expected no additional metadata RPCs on GetAllColumns, got %d", got)
	}
	if len(colsMap) != len(want) {
		t.Fatalf("expected %d cached tables, got %d", len(want), len(colsMap))
	}
	for _, tbl := range want {
		if len(colsMap[tbl.Name]) != 2 {
			t.Fatalf("expected 2 cached columns for table %s, got %d", tbl.Name, len(colsMap[tbl.Name]))
		}
	}
}

func TestBigQueryProviderGetTablesDefaultConcurrencyFallback(t *testing.T) {
	for _, configured := range []int{0, -1, -10} {
		t.Run(fmt.Sprintf("limit_%d", configured), func(t *testing.T) {
			mockTables := makeMockTables(20)
			srv, stats := newConfigurableMockBigQueryServer(t, mockBQServerConfig{
				tables:    mockTables,
				metaDelay: 15 * time.Millisecond,
			})
			defer srv.Close()

			ctx := context.Background()
			client, err := bigquery.NewClient(ctx, "test-proj",
				option.WithEndpoint(srv.URL),
				option.WithoutAuthentication(),
			)
			if err != nil {
				t.Fatalf("failed to create bigquery client: %v", err)
			}
			defer client.Close()

			provider := NewBigQueryProvider(client, "analytics")
			provider.MetadataConcurrency = configured

			tables, err := provider.GetTables(ctx)
			if err != nil {
				t.Fatalf("GetTables failed: %v", err)
			}
			if len(tables) != 16 {
				t.Fatalf("expected 16 regular tables, got %d", len(tables))
			}
			if peak := stats.peakInFlight.Load(); peak <= 1 {
				t.Fatalf("expected default concurrency > 1, got peak=%d", peak)
			} else if peak > defaultBigQueryMetadataConcurrency {
				t.Fatalf("expected peak <= default (%d), got peak=%d", defaultBigQueryMetadataConcurrency, peak)
			}
		})
	}
}

func TestBigQueryProviderGetTablesEmptyDataset(t *testing.T) {
	srv, stats := newConfigurableMockBigQueryServer(t, mockBQServerConfig{
		tables: nil,
	})
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")
	tables, err := provider.GetTables(ctx)
	if err != nil {
		t.Fatalf("GetTables failed on empty dataset: %v", err)
	}
	if tables != nil {
		t.Fatalf("expected nil tables slice for empty dataset, got %#v", tables)
	}
	if stats.listCalls.Load() != 1 || stats.metaCalls.Load() != 0 {
		t.Fatalf("expected 1 list and 0 metadata RPCs, got list=%d meta=%d", stats.listCalls.Load(), stats.metaCalls.Load())
	}

	provider.mu.Lock()
	cached := provider.cachedColumns
	provider.mu.Unlock()
	if cached == nil || len(cached) != 0 {
		t.Fatalf("expected non-nil empty cachedColumns map, got %#v", cached)
	}

	// Subsequent GetAllColumns must not re-list tables.
	colsMap, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("GetAllColumns failed on empty dataset: %v", err)
	}
	if len(colsMap) != 0 {
		t.Fatalf("expected empty columns map, got %+v", colsMap)
	}
	if stats.listCalls.Load() != 1 {
		t.Fatalf("expected GetAllColumns not to re-list tables, got listCalls=%d", stats.listCalls.Load())
	}
}

func TestBigQueryProviderGetTablesErrorDoesNotCorruptCache(t *testing.T) {
	var shouldFail atomic.Bool
	mockTables := makeMockTables(10)
	srv, _ := newConfigurableMockBigQueryServer(t, mockBQServerConfig{
		tables:    mockTables,
		metaDelay: 20 * time.Millisecond,
		failTableID: func(tableID string) bool {
			return shouldFail.Load() && tableID == "table_02"
		},
	})
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")
	provider.MetadataConcurrency = 4

	// First call succeeds and populates cache.
	initialTables, err := provider.GetTables(ctx)
	if err != nil {
		t.Fatalf("initial GetTables failed: %v", err)
	}
	if len(initialTables) != 8 {
		t.Fatalf("expected 8 regular tables, got %d", len(initialTables))
	}

	initialCols, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("initial GetAllColumns failed: %v", err)
	}

	// Second call fails on table_02; error must be wrapped and cache must stay intact.
	shouldFail.Store(true)
	_, err = provider.GetTables(ctx)
	if err == nil {
		t.Fatalf("expected GetTables error when table_02 fails, got nil")
	}
	if !strings.Contains(err.Error(), "failed to fetch metadata for BigQuery table table_02") {
		t.Fatalf("expected wrapped error mentioning table_02, got: %v", err)
	}

	afterCols, err := provider.GetAllColumns(ctx)
	if err != nil {
		t.Fatalf("GetAllColumns after failed GetTables failed: %v", err)
	}
	if !reflect.DeepEqual(afterCols, initialCols) {
		t.Fatalf("cachedColumns was corrupted after failed GetTables:\ngot:  %+v\nwant: %+v", afterCols, initialCols)
	}

	// Fresh provider with nil cache must keep cachedColumns nil on error.
	freshProvider := NewBigQueryProvider(client, "analytics")
	freshProvider.MetadataConcurrency = 4
	if _, err := freshProvider.GetTables(ctx); err == nil {
		t.Fatalf("expected error on fresh provider, got nil")
	}
	freshProvider.mu.Lock()
	freshCache := freshProvider.cachedColumns
	freshProvider.mu.Unlock()
	if freshCache != nil {
		t.Fatalf("expected nil cachedColumns after initial GetTables failure, got %#v", freshCache)
	}
}

func TestBigQueryProviderGetTablesContextCanceled(t *testing.T) {
	mockTables := makeMockTables(12)
	srv, _ := newConfigurableMockBigQueryServer(t, mockBQServerConfig{
		tables:    mockTables,
		metaDelay: 200 * time.Millisecond,
	})
	defer srv.Close()

	client, err := bigquery.NewClient(context.Background(), "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")
	provider.MetadataConcurrency = 4

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err = provider.GetTables(ctx)
	if err == nil {
		t.Fatalf("expected error on canceled context, got nil")
	}

	provider.mu.Lock()
	cached := provider.cachedColumns
	provider.mu.Unlock()
	if cached != nil {
		t.Fatalf("expected cachedColumns to remain nil on context cancellation, got %#v", cached)
	}
}

func BenchmarkBigQueryProviderGetTables(b *testing.B) {
	srv, _ := newConfigurableMockBigQueryServer(b, mockBQServerConfig{
		tables:    makeMockTables(20),
		metaDelay: 10 * time.Millisecond,
	})
	defer srv.Close()

	ctx := context.Background()
	client, err := bigquery.NewClient(ctx, "test-proj",
		option.WithEndpoint(srv.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		b.Fatalf("failed to create bigquery client: %v", err)
	}
	defer client.Close()

	provider := NewBigQueryProvider(client, "analytics")

	b.ResetTimer()
	for b.Loop() {
		tables, err := provider.GetTables(ctx)
		if err != nil {
			b.Fatalf("GetTables failed: %v", err)
		}
		if len(tables) != 16 {
			b.Fatalf("expected 16 regular tables, got %d", len(tables))
		}
	}
}
