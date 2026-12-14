// Package harvester defines metadata harvesting abstractions and files generation utilities for OKF.
package harvester

import (
	"context"
	"fmt"
	"sync"

	"cloud.google.com/go/bigquery"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/iterator"
)

const defaultBigQueryMetadataConcurrency = 16

// BigQueryProvider implements SchemaProvider for Google Cloud BigQuery using the official BigQuery SDK.
type BigQueryProvider struct {
	// Client is the official BigQuery client instance.
	Client *bigquery.Client
	// Dataset is the dataset name (e.g. "my_dataset").
	Dataset string
	// MetadataConcurrency limits the number of concurrent table metadata RPCs in GetTables.
	// Non-positive values fall back to defaultBigQueryMetadataConcurrency.
	MetadataConcurrency int

	mu            sync.Mutex
	cachedColumns map[string][]ColumnMetadata
}

// NewBigQueryProvider creates a new BigQueryProvider.
func NewBigQueryProvider(client *bigquery.Client, dataset string) *BigQueryProvider {
	return &BigQueryProvider{Client: client, Dataset: dataset}
}

// TypeString returns "BigQuery".
func (p *BigQueryProvider) TypeString() string {
	return "BigQuery"
}

// parseBigQuerySchema converts a BigQuery table schema into ColumnMetadata entries.
func parseBigQuerySchema(schema bigquery.Schema) []ColumnMetadata {
	var columns []ColumnMetadata
	for _, field := range schema {
		dataType := string(field.Type)
		if field.Repeated {
			dataType = "ARRAY<" + dataType + ">"
		}
		isNullable := !field.Required

		columns = append(columns, ColumnMetadata{
			Name:        field.Name,
			DataType:    dataType,
			IsNullable:  isNullable,
			DefaultVal:  "", // BigQuery does not expose default values in standard table schemas
			Description: field.Description,
		})
	}
	return columns
}

// GetTables queries BigQuery tables and their descriptions.
func (p *BigQueryProvider) GetTables(ctx context.Context) ([]TableMetadata, error) {
	ds := p.Client.Dataset(p.Dataset)
	it := ds.Tables(ctx)

	var refs []*bigquery.Table
	for {
		t, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to list BigQuery tables: %w", err)
		}
		refs = append(refs, t)
	}

	if len(refs) == 0 {
		p.mu.Lock()
		p.cachedColumns = make(map[string][]ColumnMetadata)
		p.mu.Unlock()
		return nil, nil
	}

	limit := p.MetadataConcurrency
	if limit <= 0 {
		limit = defaultBigQueryMetadataConcurrency
	}

	results := make([]*bigquery.TableMetadata, len(refs))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(limit)

	for i, t := range refs {
		g.Go(func() error {
			if err := gctx.Err(); err != nil {
				return err
			}
			// Fetch table metadata to retrieve the type and description
			meta, err := t.Metadata(gctx)
			if err != nil {
				return fmt.Errorf("failed to fetch metadata for BigQuery table %s: %w", t.TableID, err)
			}
			results[i] = meta
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	var tables []TableMetadata
	cached := make(map[string][]ColumnMetadata)
	for i, t := range refs {
		meta := results[i]
		// Only include standard base tables (exclude views, external tables, materialised views, etc. if required)
		if meta.Type == bigquery.RegularTable {
			tables = append(tables, TableMetadata{
				Name:        t.TableID,
				Description: meta.Description,
			})
			cached[t.TableID] = parseBigQuerySchema(meta.Schema)
		}
	}

	p.mu.Lock()
	p.cachedColumns = cached
	p.mu.Unlock()

	return tables, nil
}

// GetColumns queries BigQuery columns and column descriptions using table schemas.
func (p *BigQueryProvider) GetColumns(ctx context.Context, tableName string) ([]ColumnMetadata, error) {
	t := p.Client.Dataset(p.Dataset).Table(tableName)
	meta, err := t.Metadata(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch metadata for BigQuery table %q: %w", tableName, err)
	}

	return parseBigQuerySchema(meta.Schema), nil
}

// GetAllColumns returns cached column schemas for all regular tables in the dataset.
// If GetTables has not been called yet, it runs table discovery first to populate the cache.
func (p *BigQueryProvider) GetAllColumns(ctx context.Context) (map[string][]ColumnMetadata, error) {
	p.mu.Lock()
	cached := p.cachedColumns
	p.mu.Unlock()

	if cached == nil {
		if _, err := p.GetTables(ctx); err != nil {
			return nil, err
		}
		p.mu.Lock()
		cached = p.cachedColumns
		p.mu.Unlock()
	}

	result := make(map[string][]ColumnMetadata, len(cached))
	for tableName, cols := range cached {
		if len(cols) > 0 {
			copied := make([]ColumnMetadata, len(cols))
			copy(copied, cols)
			result[tableName] = copied
		} else {
			result[tableName] = nil
		}
	}
	return result, nil
}

// GetForeignKeys returns nil, nil as BigQuery does not enforce standard relational foreign keys.
func (p *BigQueryProvider) GetForeignKeys(ctx context.Context) ([]ForeignKeyMetadata, error) {
	return nil, nil
}
