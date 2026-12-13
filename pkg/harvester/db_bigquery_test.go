package harvester

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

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
