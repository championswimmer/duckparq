package storage

import (
	"context"
	"fmt"
	"strconv"
)

type DuckDBMemoryTag struct {
	Tag                   string `json:"tag"`
	MemoryUsageBytes      int64  `json:"memory_usage_bytes"`
	TemporaryStorageBytes int64  `json:"temporary_storage_bytes"`
}

type DuckDBMemoryDiagnostics struct {
	MemoryLimit                    string            `json:"memory_limit"`
	Threads                        int               `json:"threads"`
	ExternalFileCacheEnabled       bool              `json:"external_file_cache_enabled"`
	MemoryUsageBytes               int64             `json:"memory_usage_bytes"`
	TemporaryStorageBytes          int64             `json:"temporary_storage_bytes"`
	ExternalFileCacheLoadedEntries int64             `json:"external_file_cache_loaded_entries"`
	ExternalFileCacheLoadedBytes   int64             `json:"external_file_cache_loaded_bytes"`
	TemporaryFiles                 int64             `json:"temporary_files"`
	TemporaryFileBytes             int64             `json:"temporary_file_bytes"`
	ByTag                          []DuckDBMemoryTag `json:"by_tag"`
}

func (e *DuckLakeEngine) MemoryDiagnostics(ctx context.Context) (DuckDBMemoryDiagnostics, error) {
	var result DuckDBMemoryDiagnostics
	ctx, release, err := e.beginRead(ctx)
	if err != nil {
		return result, err
	}
	defer release()

	db := e.databaseMust()
	rows, err := db.QueryContext(ctx, `SELECT tag, memory_usage_bytes, temporary_storage_bytes FROM duckdb_memory() ORDER BY tag`)
	if err != nil {
		return result, fmt.Errorf("query duckdb memory: %w", contextOrError(ctx, err))
	}
	for rows.Next() {
		var tag DuckDBMemoryTag
		if err := rows.Scan(&tag.Tag, &tag.MemoryUsageBytes, &tag.TemporaryStorageBytes); err != nil {
			rows.Close()
			return result, fmt.Errorf("scan duckdb memory: %w", contextOrError(ctx, err))
		}
		result.MemoryUsageBytes += tag.MemoryUsageBytes
		result.TemporaryStorageBytes += tag.TemporaryStorageBytes
		result.ByTag = append(result.ByTag, tag)
	}
	if err := rows.Close(); err != nil {
		return result, fmt.Errorf("close duckdb memory rows: %w", contextOrError(ctx, err))
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate duckdb memory: %w", contextOrError(ctx, err))
	}

	rows, err = db.QueryContext(ctx, `SELECT name, value FROM duckdb_settings() WHERE name IN ('memory_limit', 'threads', 'enable_external_file_cache')`)
	if err != nil {
		return result, fmt.Errorf("query duckdb memory settings: %w", contextOrError(ctx, err))
	}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			rows.Close()
			return result, fmt.Errorf("scan duckdb memory settings: %w", contextOrError(ctx, err))
		}
		switch name {
		case "memory_limit":
			result.MemoryLimit = value
		case "threads":
			result.Threads, err = strconv.Atoi(value)
			if err != nil {
				rows.Close()
				return result, fmt.Errorf("parse duckdb thread count %q: %w", value, err)
			}
		case "enable_external_file_cache":
			result.ExternalFileCacheEnabled, err = strconv.ParseBool(value)
			if err != nil {
				rows.Close()
				return result, fmt.Errorf("parse duckdb external file cache setting %q: %w", value, err)
			}
		}
	}
	if err := rows.Close(); err != nil {
		return result, fmt.Errorf("close duckdb memory setting rows: %w", contextOrError(ctx, err))
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate duckdb memory settings: %w", contextOrError(ctx, err))
	}

	if err := db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(nr_bytes), 0) FROM duckdb_external_file_cache() WHERE loaded`).Scan(
		&result.ExternalFileCacheLoadedEntries, &result.ExternalFileCacheLoadedBytes,
	); err != nil {
		return result, fmt.Errorf("query duckdb external file cache: %w", contextOrError(ctx, err))
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM duckdb_temporary_files()`).Scan(
		&result.TemporaryFiles, &result.TemporaryFileBytes,
	); err != nil {
		return result, fmt.Errorf("query duckdb temporary files: %w", contextOrError(ctx, err))
	}
	return result, nil
}
