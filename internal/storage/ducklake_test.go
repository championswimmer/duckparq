package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
)

type memObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func newMemObjectStore() *memObjectStore {
	return &memObjectStore{objects: make(map[string][]byte)}
}

func (m *memObjectStore) PutObject(_ context.Context, key string, body io.Reader, _ int64) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = b
	return nil
}

func TestDuckDBResourceLimitsApplyAcrossConnectionsAndPoolResets(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
		DuckDBMemoryLimit:  384 << 20,
		DuckDBThreads:      3,
		DuckDBMaxTempSize:  3 << 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	tempDir := filepath.Join(dir, "duckdb-tmp")
	if info, err := os.Stat(tempDir); err != nil || !info.IsDir() {
		t.Fatalf("temporary directory = %v, %v", info, err)
	}
	assertDuckDBResourceLimits(t, engine, "384.0 MiB", "3", "3.0 GiB", filepath.ToSlash(tempDir))

	invalid := engine.SetDuckDBResourceLimits(t.Context(), 128<<20, 2, 1<<30)
	if invalid == nil {
		t.Fatal("SetDuckDBResourceLimits accepted less than 128 MiB per thread")
	}
	assertDuckDBResourceLimits(t, engine, "384.0 MiB", "3", "3.0 GiB", filepath.ToSlash(tempDir))

	if err := engine.SetDuckDBResourceLimits(t.Context(), 256<<20, 2, 1<<30); err != nil {
		t.Fatal(err)
	}
	assertDuckDBResourceLimits(t, engine, "256.0 MiB", "2", "1.0 GiB", filepath.ToSlash(tempDir))

	if err := engine.resetConnectionPool(); err != nil {
		t.Fatal(err)
	}
	assertDuckDBResourceLimits(t, engine, "256.0 MiB", "2", "1.0 GiB", filepath.ToSlash(tempDir))
}

func TestDuckDBResourceDefaultsAndEphemeralDirectoryCleanup(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	tempDir := engine.duckDBTempDir
	assertDuckDBResourceLimits(t, engine, "512.0 MiB", "2", "2.0 GiB", filepath.ToSlash(tempDir))
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tempDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ephemeral DuckDB temporary directory still exists: %v", err)
	}
}

func assertDuckDBResourceLimits(t *testing.T, engine *DuckLakeEngine, memory, threads, maxTemp, tempDir string) {
	t.Helper()
	db := engine.databaseMust()
	conns := make([]*sql.Conn, 0, 2)
	for range 2 {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	defer func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}()

	for i, conn := range conns {
		rows, err := conn.QueryContext(t.Context(), `
				SELECT name, value
				FROM duckdb_settings()
				WHERE name IN ('memory_limit', 'threads', 'temp_directory', 'max_temp_directory_size')`)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]string)
		for rows.Next() {
			var name, value string
			if err := rows.Scan(&name, &value); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			got[name] = value
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"memory_limit":            memory,
			"threads":                 threads,
			"max_temp_directory_size": maxTemp,
			"temp_directory":          tempDir,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("connection %d settings = %v, want %v", i, got, want)
		}
	}
}

func (m *memObjectStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("object %q not found", key)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *memObjectStore) ListObjects(_ context.Context, prefix string) ([]ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ObjectInfo
	for k, v := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(v))})
		}
	}
	return out, nil
}

func (m *memObjectStore) DeleteObject(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

func TestNextDailyMaintenanceTime(t *testing.T) {
	before := time.Date(2026, 3, 15, 0, 15, 0, 0, time.UTC)
	if got := NextDailyMaintenanceTime(before, DefaultMaintenanceOffset); !got.Equal(time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)) {
		t.Fatalf("NextDailyMaintenanceTime(before) = %v", got)
	}

	exact := time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)
	if got := NextDailyMaintenanceTime(exact, DefaultMaintenanceOffset); !got.Equal(time.Date(2026, 3, 16, 0, 30, 0, 0, time.UTC)) {
		t.Fatalf("NextDailyMaintenanceTime(exact) = %v", got)
	}

	after := time.Date(2026, 3, 15, 14, 0, 0, 0, time.UTC)
	if got := NextDailyMaintenanceTime(after, 0); !got.Equal(time.Date(2026, 3, 16, 0, 30, 0, 0, time.UTC)) {
		t.Fatalf("NextDailyMaintenanceTime(after, 0) = %v", got)
	}
}

func TestNextCompactionTime(t *testing.T) {
	now := time.Date(2026, 3, 15, 6, 0, 0, 0, time.UTC)
	if got, want := NextCompactionTime(now, 6*time.Hour), time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextCompactionTime(exact) = %v, want %v", got, want)
	}
	late := time.Date(2026, 3, 15, 23, 59, 0, 0, time.UTC)
	if got, want := NextCompactionTime(late, 6*time.Hour), time.Date(2026, 3, 16, 6, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextCompactionTime(late) = %v, want %v", got, want)
	}
}

// TestDuckLakeRunCompactionDefaultsMergeFlushSizedFiles guards the built-in
// thresholds: a one-minute flush writes a few-KB Parquet file per partition,
// and the defaults must treat those as small. The former 4096-byte default
// excluded every real flush file, so production never compacted.
func TestDuckLakeRunCompactionDefaultsMergeFlushSizedFiles(t *testing.T) {
	ctx := t.Context()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:    filepath.Join(t.TempDir(), "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	ts := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	const flushes = defaultCompactionMinFiles + 4
	const spansPerFlush = 40 // ~6 KB per file, like a production flush
	for i := range flushes {
		spans := make([]ingest.Span, 0, spansPerFlush)
		for j := range spansPerFlush {
			start := ts.Add(time.Duration(i)*time.Minute + time.Duration(j)*time.Millisecond)
			spans = append(spans, ingest.Span{
				TraceID: fmt.Sprintf("%032x", i+1), SpanID: fmt.Sprintf("%016x", i*100+j+1),
				ServiceName: "api", Name: "GET /items", Kind: "SERVER",
				StartTime: start, EndTime: start.Add(5 * time.Millisecond), DurationMs: 5,
				StatusCode: "OK", Attributes: map[string]string{"http.route": "/items", "http.method": "GET"},
			})
		}
		if err := engine.InsertSpans(ctx, spans); err != nil {
			t.Fatal(err)
		}
	}
	var smallest int64
	if err := engine.databaseMust().QueryRowContext(ctx,
		"SELECT min(data_file_size_bytes) FROM ducklake_list_files('lake', 'spans')").Scan(&smallest); err != nil {
		t.Fatal(err)
	}
	if smallest <= 4096 {
		t.Fatalf("fixture files too small to model production flushes: %d bytes", smallest)
	}
	before := countLakeFiles(t, engine, "spans")
	if before != flushes {
		t.Fatalf("span files before compaction = %d, want %d", before, flushes)
	}
	report, err := engine.RunCompaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after := countLakeFiles(t, engine, "spans")
	if report.FilesMerged < flushes || after >= before {
		t.Fatalf("default compaction did not merge flush-sized files: before=%d after=%d report=%+v", before, after, report)
	}
	spans, err := engine.QuerySpans(ctx, QueryParams{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != flushes*spansPerFlush {
		t.Fatalf("spans after compaction = %d, want %d", len(spans), flushes*spansPerFlush)
	}
}

func countLakeFiles(t *testing.T, engine *DuckLakeEngine, table string) int {
	t.Helper()
	var n int
	if err := engine.databaseMust().QueryRowContext(t.Context(),
		"SELECT count(DISTINCT data_file) FROM ducklake_list_files('lake', '"+table+"') WHERE delete_file IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDuckLakeRunCompactionThresholdAndReport(t *testing.T) {
	ctx := t.Context()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:           filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:              filepath.Join(t.TempDir(), "data"),
		CompactionMinFiles:    4,
		CompactionMaxFileSize: 1 << 20,
		CompactionMaxFiles:    8,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	ts := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		if err := engine.InsertMetrics(ctx, []ingest.MetricPoint{{
			Name: "requests", ServiceName: "api", Type: "gauge",
			Timestamp: ts.Add(time.Duration(i) * time.Minute), Value: float64(i),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	report, err := engine.RunCompaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesMerged != 0 || report.FilesConsidered != 3 {
		t.Fatalf("below-threshold report = %+v", report)
	}

	for i := 3; i < 8; i++ {
		if err := engine.InsertMetrics(ctx, []ingest.MetricPoint{{
			Name: "requests", ServiceName: "api", Type: "gauge",
			Timestamp: ts.Add(time.Duration(i) * time.Minute), Value: float64(i),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	report, err = engine.RunCompaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.TablesChecked != 3 || report.TablesCompacted != 1 ||
		report.FilesMerged == 0 || report.FilesCreated == 0 ||
		report.BytesMerged == 0 || report.BytesCreated == 0 {
		t.Fatalf("compaction report = %+v", report)
	}
	metrics, err := engine.QueryMetrics(ctx, QueryParams{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 8 {
		t.Fatalf("metrics after compaction = %d, want 8", len(metrics))
	}
	operation := engine.Diagnostics().Operations["compaction"]
	if operation.Acquisitions != 2 || operation.Errors != 0 || operation.LastSuccessAt == nil {
		t.Fatalf("compaction diagnostics = %+v", operation)
	}
}

func TestDailyMaintenanceUsesBoundedPerTableCompaction(t *testing.T) {
	ctx := t.Context()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:           filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:              filepath.Join(t.TempDir(), "data"),
		CompactionMinFiles:    20,
		CompactionMaxFileSize: 1 << 20,
		CompactionMaxFiles:    2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	ts := time.Now().UTC().Truncate(time.Minute)
	for i := range 6 {
		at := ts.Add(time.Duration(i) * time.Second)
		if err := engine.FlushBatch(ctx, ingest.Batch{
			Spans: []ingest.Span{{
				TraceID:     fmt.Sprintf("trace-%d", i),
				SpanID:      fmt.Sprintf("span-%d", i),
				ServiceName: "api",
				Name:        "request",
				Kind:        "SERVER",
				StartTime:   at,
				EndTime:     at.Add(time.Millisecond),
				DurationMs:  1,
				StatusCode:  "OK",
			}},
			Metrics: []ingest.MetricPoint{{
				Name:        "requests",
				ServiceName: "api",
				Type:        "gauge",
				Timestamp:   at,
				Value:       float64(i),
			}},
			Logs: []ingest.LogRecord{{
				Timestamp:   at,
				ServiceName: "api",
				Severity:    "INFO",
				Body:        fmt.Sprintf("request %d", i),
			}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	report, err := engine.RunMaintenance(ctx, ts.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	merge := maintenanceStage(t, report, "merge")
	if report.FilesMerged != 0 || merge.Outcome != "success" || merge.FilesConsidered != 18 {
		t.Fatalf("below-threshold maintenance merge = %+v, report=%+v", merge, report)
	}
	for _, table := range []string{"spans", "metrics", "logs"} {
		if got := countLakeFiles(t, engine, table); got != 6 {
			t.Fatalf("lake.%s files after skipped merge = %d, want 6", table, got)
		}
	}

	engine.SetCompactionLimits(2, 1<<20, 2)
	report, err = engine.RunMaintenance(ctx, ts.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	merge = maintenanceStage(t, report, "merge")
	if report.FilesMerged == 0 {
		t.Fatal("daily merge processed no eligible files")
	}
	if merge.FilesProcessed != report.FilesMerged ||
		merge.FilesCreated == 0 ||
		merge.BytesConsidered == 0 ||
		merge.BytesProcessed == 0 ||
		merge.BytesCreated == 0 {
		t.Fatalf("bounded merge stage = %+v, report=%+v", merge, report)
	}
	for _, table := range []string{"spans", "metrics", "logs"} {
		wantSQL := buildDuckLakeCompactionSQL(table, 1<<20, 2)
		if wantSQL != fmt.Sprintf(
			"CALL ducklake_merge_adjacent_files('lake', '%s', max_file_size => 1048576, max_compacted_files => 2)",
			table,
		) {
			t.Fatalf("bounded compaction SQL = %q", wantSQL)
		}
	}

	merge = maintenanceStage(t, report, "merge")
	if merge.FilesConsidered != 18 {
		t.Fatalf("multi-table merge considered %d files, want 18", merge.FilesConsidered)
	}
}

func TestDailyMaintenanceReportsStagesAndCanceledCompaction(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: ":memory:",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	report, err := engine.RunMaintenance(t.Context(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	wantStages := []string{
		"retention", "rewrite", "merge", "snapshot_expiration",
		"cleanup", "service_index", "catalog_snapshot", "catalog_backup_upload",
	}
	if len(report.Stages) != len(wantStages) {
		t.Fatalf("maintenance stages = %+v, want %v", report.Stages, wantStages)
	}
	for i, name := range wantStages {
		stage := report.Stages[i]
		if stage.Name != name {
			t.Fatalf("maintenance stage %d = %+v, want %q", i, stage, name)
		}
		if stage.Outcome == "failed" || stage.Outcome == "canceled" {
			t.Fatalf("successful maintenance stage failed: %+v", stage)
		}
		if stage.Outcome == "success" && stage.Elapsed <= 0 {
			t.Fatalf("successful stage has no timing: %+v", stage)
		}
	}

	conn, err := engine.databaseMust().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	compaction, err := engine.runCompactionOnConn(canceled, conn)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled connection-scoped compaction = %v, want context canceled", err)
	}
	if compaction.TablesChecked != 0 || compaction.FilesConsidered != 0 {
		t.Fatalf("canceled compaction started work: %+v", compaction)
	}
}

func TestBuildDuckLakeCompactionSQLUsesConfiguredBounds(t *testing.T) {
	got := buildDuckLakeCompactionSQL("spans", 64<<20, 64)
	want := "CALL ducklake_merge_adjacent_files('lake', 'spans', max_file_size => 67108864, max_compacted_files => 64)"
	if got != want {
		t.Fatalf("compaction SQL = %q, want %q", got, want)
	}
	if got := buildDuckLakeCompactionSQL("logs", 1<<20, 3); strings.Contains(got, "'lake')") {
		t.Fatalf("compaction SQL used an unbounded lake-wide call: %s", got)
	}
}

func maintenanceStage(t *testing.T, report MaintenanceReport, name string) MaintenanceStageReport {
	t.Helper()
	for _, stage := range report.Stages {
		if stage.Name == name {
			return stage
		}
	}
	t.Fatalf("maintenance report has no %q stage: %+v", name, report.Stages)
	return MaintenanceStageReport{}
}

func TestBuildS3SecretSQL(t *testing.T) {
	sqlStr, err := BuildS3SecretSQL(config.S3Config{
		Endpoint:        "http://127.0.0.1:9000/",
		Bucket:          "obs",
		Region:          "",
		AccessKeyID:     "ak'1",
		SecretAccessKey: "sk",
		ForcePathStyle:  true,
	})
	if err != nil {
		t.Fatalf("BuildS3SecretSQL: %v", err)
	}
	for _, want := range []string{
		"KEY_ID 'ak''1'",
		"REGION 'auto'",
		"ENDPOINT '127.0.0.1:9000'",
		"USE_SSL false",
		"URL_STYLE 'path'",
	} {
		if !strings.Contains(sqlStr, want) {
			t.Fatalf("expected %q in SQL:\n%s", want, sqlStr)
		}
	}
}

func TestInstallDuckDBExtensionsAndOfflineLoad(t *testing.T) {
	tmp := t.TempDir()
	extDir := filepath.Join(tmp, "extensions")
	emptyHome := filepath.Join(tmp, "empty-home")
	if err := os.MkdirAll(emptyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", emptyHome)

	ctx := t.Context()
	if err := InstallDuckDBExtensions(ctx, extDir); err != nil {
		t.Fatalf("InstallDuckDBExtensions: %v", err)
	}

	var extFiles []string
	if err := filepath.WalkDir(extDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".duckdb_extension") {
			extFiles = append(extFiles, d.Name())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(extFiles)
	if !slices.Contains(extFiles, "ducklake.duckdb_extension") || !slices.Contains(extFiles, "httpfs.duckdb_extension") {
		t.Fatalf("expected ducklake and httpfs extension files in %s, got %v", extDir, extFiles)
	}

	// Verify offline loading with autoinstall/autoload disabled.
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	offlineSQL := fmt.Sprintf(
		"SET extension_directory = '%s'; SET autoinstall_known_extensions = false; SET autoload_known_extensions = false; LOAD httpfs; LOAD ducklake;",
		filepath.ToSlash(extDir),
	)
	if _, err := db.ExecContext(ctx, offlineSQL); err != nil {
		t.Fatalf("offline LOAD with autoinstall_known_extensions=false failed: %v", err)
	}

	// Verify DuckLakeEngine uses ExtensionDir directly.
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:  filepath.Join(tmp, "catalog.ducklake"),
		DataPath:     filepath.Join(tmp, "data"),
		ExtensionDir: extDir,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine with ExtensionDir: %v", err)
	}
	defer func() { _ = engine.Close() }()

	var installPath string
	if err := engine.db.QueryRowContext(ctx, "SELECT install_path FROM duckdb_extensions() WHERE extension_name = 'ducklake'").Scan(&installPath); err != nil {
		t.Fatalf("query ducklake install_path: %v", err)
	}
	if !strings.HasPrefix(filepath.ToSlash(installPath), filepath.ToSlash(extDir)) {
		t.Fatalf("expected ducklake loaded from %s, got %s", extDir, installPath)
	}
}

func TestDuckLakeEngineCRUDAndFullFidelity(t *testing.T) {
	ctx := t.Context()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: ":memory:",
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine(:memory:): %v", err)
	}
	defer func() { _ = engine.Close() }()

	if engine.S3Ready() {
		t.Fatal("expected S3Ready() == false for local engine")
	}

	t1 := time.Date(2026, 3, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	obs := t2.Add(50 * time.Millisecond)
	metricStart := t1.Add(-time.Minute)
	histSum := 100.0

	batch := ingest.Batch{
		Spans: []ingest.Span{
			{
				TraceID:       "tr-1",
				SpanID:        "sp-1",
				ParentSpanID:  "",
				ServiceName:   "api",
				Name:          "GET /users",
				Kind:          "SERVER",
				StartTime:     t1,
				EndTime:       t1.Add(12 * time.Millisecond),
				DurationMs:    12.0,
				StatusCode:    "OK",
				Attributes:    map[string]string{"http.method": "GET"},
				TraceState:    "rojo=00f067aa0ba902b7",
				StatusMessage: "handled",
				ScopeName:     "otel-http",
				ScopeVersion:  "1.2.3",
				Events: []ingest.SpanEvent{{
					Timestamp:  t1.Add(2 * time.Millisecond),
					Name:       "cache.miss",
					Attributes: map[string]string{"key": "u1"},
				}},
				Links: []ingest.SpanLink{{
					TraceID:    "tr-0",
					SpanID:     "sp-0",
					TraceState: "congo=t61rcWkgMzE",
					Attributes: map[string]string{"rel": "parent"},
				}},
			},
			{
				TraceID:     "tr-2",
				SpanID:      "sp-2",
				ServiceName: "worker",
				Name:        "job.run",
				Kind:        "INTERNAL",
				StartTime:   t2,
				EndTime:     t2.Add(30 * time.Millisecond),
				DurationMs:  30.0,
				StatusCode:  "ERROR",
			},
		},
		Metrics: []ingest.MetricPoint{
			{
				Name:                   "http.requests",
				ServiceName:            "api",
				Type:                   "sum",
				Timestamp:              t1,
				Value:                  5,
				Unit:                   "1",
				Attributes:             map[string]string{"route": "/users"},
				StartTime:              &metricStart,
				AggregationTemporality: "CUMULATIVE",
				IsMonotonic:            true,
				ScopeName:              "otel-http",
				ScopeVersion:           "1.2.3",
			},
			{
				Name:        "latency",
				ServiceName: "worker",
				Type:        "histogram",
				Timestamp:   t2,
				Value:       100,
				Unit:        "ms",
				Histogram: &ingest.HistogramData{
					Count:          2,
					Sum:            &histSum,
					ExplicitBounds: []float64{10, 100},
					BucketCounts:   []uint64{1, 1, 0},
				},
			},
		},
		Logs: []ingest.LogRecord{
			{
				Timestamp:         t1,
				ServiceName:       "api",
				Severity:          "INFO",
				Body:              "started",
				TraceID:           "tr-1",
				SpanID:            "sp-1",
				Attributes:        map[string]string{"env": "prod"},
				ObservedTimestamp: &obs,
				SeverityNumber:    9,
				EventName:         "app.start",
				ScopeName:         "logger",
				ScopeVersion:      "0.1",
			},
			{
				Timestamp:   t2,
				ServiceName: "billing",
				Severity:    "ERROR",
				Body:        "charge failed",
				TraceID:     "tr-2",
				SpanID:      "sp-2",
			},
		},
	}

	if err := engine.FlushBatch(ctx, ingest.Batch{}); err != nil {
		t.Fatalf("empty FlushBatch: %v", err)
	}
	if err := engine.FlushBatch(ctx, batch); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	services, err := engine.Services(ctx)
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	if !reflect.DeepEqual(services, []string{"api", "billing", "worker"}) {
		t.Fatalf("Services = %v, want [api billing worker]", services)
	}

	boundedServices, err := engine.ServicesWithParams(ctx, QueryParams{
		Start: t1,
		End:   t1.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("ServicesWithParams: %v", err)
	}
	if !reflect.DeepEqual(boundedServices, []string{"api"}) {
		t.Fatalf("ServicesWithParams = %v, want [api]", boundedServices)
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{Service: "api", TraceID: "tr-1"})
	if err != nil {
		t.Fatalf("QuerySpans: %v", err)
	}
	if len(spans) != 1 || spans[0].TraceState != "rojo=00f067aa0ba902b7" || len(spans[0].Events) != 1 || len(spans[0].Links) != 1 {
		t.Fatalf("unexpected QuerySpans result: %+v", spans)
	}

	allSpans, err := engine.QuerySpans(ctx, QueryParams{Limit: 10})
	if err != nil || len(allSpans) != 2 || allSpans[0].SpanID != "sp-2" {
		t.Fatalf("QuerySpans DESC order failed: err=%v spans=%+v", err, allSpans)
	}

	metrics, err := engine.QueryMetrics(ctx, QueryParams{MetricName: "latency"})
	if err != nil {
		t.Fatalf("QueryMetrics: %v", err)
	}
	if len(metrics) != 1 || metrics[0].Histogram == nil || metrics[0].Histogram.Count != 2 {
		t.Fatalf("unexpected QueryMetrics result: %+v", metrics)
	}

	sumMetrics, err := engine.QueryMetrics(ctx, QueryParams{MetricName: "http.requests"})
	if err != nil {
		t.Fatalf("QueryMetrics(sum): %v", err)
	}
	if len(sumMetrics) != 1 || sumMetrics[0].StartTime == nil || !sumMetrics[0].IsMonotonic {
		t.Fatalf("unexpected sum metric result: %+v", sumMetrics)
	}

	logs, err := engine.QueryLogs(ctx, QueryParams{Severities: []string{"error"}})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if len(logs) != 1 || logs[0].ServiceName != "billing" {
		t.Fatalf("unexpected QueryLogs result: %+v", logs)
	}

	infoLogs, err := engine.QueryLogs(ctx, QueryParams{TraceID: "tr-1"})
	if err != nil || len(infoLogs) != 1 || infoLogs[0].ObservedTimestamp == nil || infoLogs[0].SeverityNumber != 9 {
		t.Fatalf("unexpected infoLogs: err=%v logs=%+v", err, infoLogs)
	}

	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("idempotent Close: %v", err)
	}
	if err := engine.InsertSpans(ctx, batch.Spans[:1]); !errors.Is(err, errEngineClosed) {
		t.Fatalf("expected errEngineClosed after Close, got %v", err)
	}
}

func TestDuckLakeMetricDistributionPersistence(t *testing.T) {
	t.Run("disk", func(t *testing.T) {
		exerciseMetricDistributionPersistence(t, config.S3Config{})
	})
	if endpoint := strings.TrimSpace(os.Getenv("DUCKPARQ_TEST_MINIO_ENDPOINT")); endpoint != "" {
		t.Run("minio", func(t *testing.T) {
			exerciseMetricDistributionPersistence(t, config.S3Config{
				Endpoint:        endpoint,
				Bucket:          "duckparq-distribution-test",
				Prefix:          "distribution-" + strconv.FormatInt(time.Now().UnixNano(), 10),
				Region:          "us-east-1",
				AccessKeyID:     "minioadmin",
				SecretAccessKey: "minioadmin",
				ForcePathStyle:  true,
			})
		})
	}
}

func exerciseMetricDistributionPersistence(t *testing.T, s3 config.S3Config) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "catalog.ducklake")
	dataPath := filepath.Join(dir, "data")
	opts := DuckLakeOptions{CatalogPath: catalogPath, DataPath: dataPath, S3: s3}
	engine, err := NewDuckLakeEngine(opts)
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}

	beforeMidnight := time.Date(2026, 4, 5, 23, 59, 56, 0, time.UTC)
	afterMidnight := time.Date(2026, 4, 6, 0, 0, 1, 0, time.UTC)
	startBefore := beforeMidnight.Add(-time.Minute)
	startAfter := afterMidnight.Add(-time.Minute)
	zero, two, three, four, ten := 0.0, 2.0, 3.0, 4.0, 10.0

	first := []ingest.MetricPoint{
		{
			Name: "latency.explicit", ServiceName: "api", Type: "histogram",
			Timestamp: beforeMidnight, StartTime: &startBefore, Value: 2, Unit: "ms",
			AggregationTemporality: "DELTA",
			Attributes:             map[string]string{"route": "/checkout", "histogram.count": "2", "histogram.sum": "4"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindOTLPExplicit, Count: 2, Sum: &four,
				Min: &zero, Max: &four, ExplicitBounds: []float64{0, 2, 5}, BucketCounts: []uint64{0, 1, 1, 0},
			},
		},
		{
			Name: "latency.exponential", ServiceName: "api", Type: "exponential_histogram",
			Timestamp: beforeMidnight.Add(time.Second), StartTime: &startBefore, Value: 3, Unit: "ms",
			AggregationTemporality: "CUMULATIVE",
			Attributes:             map[string]string{"route": "/checkout", "histogram.count": "2"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindOTLPExponential, Count: 2, Scale: 0,
				ZeroCount: 1, ZeroThreshold: 0,
				Positive: &ingest.ExponentialBuckets{Offset: -1, BucketCounts: []uint64{1}},
			},
		},
		{
			Name: "latency.ddsketch", ServiceName: "worker", Type: "histogram",
			Timestamp: beforeMidnight.Add(2 * time.Second), StartTime: &startBefore, Value: 3, Unit: "ms",
			AggregationTemporality: "DELTA",
			Attributes:             map[string]string{"env": "prod", "histogram.count": "2", "histogram.sum": "6"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindDatadogDDSketch, Count: 2, Sum: &zero, Min: &two, Max: &four,
				BucketKeys: []int32{-2, 7}, BucketCounts: []uint64{1, 1}, BucketMapping: "datadog.ddsketch",
			},
		},
	}
	second := []ingest.MetricPoint{
		{
			Name: "latency.gk", ServiceName: "worker", Type: "histogram",
			Timestamp: afterMidnight, StartTime: &startAfter, Value: 3, Unit: "ms",
			AggregationTemporality: "DELTA",
			Attributes:             map[string]string{"env": "prod", "histogram.count": "2"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindDatadogGKArray, Count: 2, Min: &zero, Max: &four,
				BucketValues: []float64{0, 4}, BucketCounts: []uint64{1, 1}, BucketDeltas: []uint32{0, 1},
				BucketMapping: "datadog.gkarray",
			},
		},
		{
			Name: "latency.raw", ServiceName: "api", Type: "histogram",
			Timestamp: afterMidnight.Add(time.Second), StartTime: &startAfter, Value: 2.5, Unit: "ms",
			AggregationTemporality: "DELTA",
			Attributes:             map[string]string{"route": "/orders", "histogram.count": "2"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindRawBounded, Count: 2, Sum: &zero, Min: &two, Max: &three,
				BucketKeys: []int32{35, 56}, BucketCounts: []uint64{1, 1},
				BucketMapping: "duckparq.signed-log1.02-clamped-v1",
			},
		},
		{
			Name: "latency.summary", ServiceName: "api", Type: "summary",
			Timestamp: afterMidnight.Add(2 * time.Second), StartTime: &startAfter, Value: 2.5, Unit: "ms",
			Attributes: map[string]string{
				"route": "/orders", "summary.count": "2", "summary.sum": "5", "summary.quantile.0.5": "2", "summary.quantile.0.99": "4",
			},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindOTLPSummary, Count: 2, Sum: &zero,
				QuantileValues: []ingest.QuantileValue{{Quantile: 0.5, Value: 2}, {Quantile: 0.99, Value: 4}},
			},
		},
		{
			Name: "latency.dd-summary", ServiceName: "worker", Type: "histogram",
			Timestamp: afterMidnight.Add(3 * time.Second), StartTime: &startAfter, Value: 10, Unit: "ms",
			AggregationTemporality: "DELTA",
			Attributes:             map[string]string{"env": "prod", "histogram.count": "1", "histogram.sum": "10"},
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindDatadogSummary, Count: 1, Sum: &ten, Min: &ten, Max: &ten,
			},
		},
	}
	if err := engine.FlushBatch(ctx, ingest.Batch{Metrics: first}); err != nil {
		t.Fatalf("first flush: %v", err)
	}
	if err := engine.FlushBatch(ctx, ingest.Batch{Metrics: second}); err != nil {
		t.Fatalf("second flush: %v", err)
	}

	legacyHist := `{"count":0,"sum":0,"min":0}`
	legacyAttrs := `{"route":"/legacy","histogram.count":"0","histogram.sum":"0"}`
	legacySummaryAttrs := `{"route":"/legacy","summary.count":"2","summary.sum":"0","summary.quantile.0.99":"3.5"}`
	if _, err := engine.db.ExecContext(ctx, `INSERT INTO lake.metrics (
		name, service_name, type, timestamp, value, unit, attributes, start_time,
		aggregation_temporality, is_monotonic, scope_name, scope_version, histogram
	) VALUES (?, 'api', 'histogram', ?, 0, 'ms', ?, ?, 'DELTA', false, '', '', ?),
		(?, 'api', 'summary', ?, 0, 'ms', ?, ?, '', false, '', '', '')`,
		"latency.legacy", beforeMidnight, legacyAttrs, beforeMidnight, legacyHist,
		"latency.legacy-summary", afterMidnight, legacySummaryAttrs, afterMidnight,
	); err != nil {
		t.Fatalf("insert legacy rows: %v", err)
	}

	var filesBefore []string
	if s3.Bucket == "" {
		for _, ts := range []time.Time{beforeMidnight, afterMidnight} {
			partDir := filepath.Join(dataPath, "main", "metrics",
				fmt.Sprintf("year=%d", ts.Year()), fmt.Sprintf("month=%d", int(ts.Month())), fmt.Sprintf("day=%d", ts.Day()))
			files, err := filepath.Glob(filepath.Join(partDir, "*.parquet"))
			if err != nil || len(files) == 0 {
				t.Fatalf("UTC partition %s missing parquet files: %v, %v", partDir, files, err)
			}
			filesBefore = append(filesBefore, files...)
		}
		slices.Sort(filesBefore)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	engine, err = NewDuckLakeEngine(opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = engine.Close() }()
	got, err := engine.QueryMetrics(ctx, QueryParams{Limit: 100})
	if err != nil {
		t.Fatalf("QueryMetrics after reopen: %v", err)
	}
	if len(got) != 9 {
		t.Fatalf("QueryMetrics after reopen returned %d rows, want 9: %+v", len(got), got)
	}
	byName := make(map[string]ingest.MetricPoint, len(got))
	for _, metric := range got {
		byName[metric.Name] = metric
	}
	wantKinds := map[string]ingest.HistogramKind{
		"latency.explicit":       ingest.HistogramKindOTLPExplicit,
		"latency.exponential":    ingest.HistogramKindOTLPExponential,
		"latency.ddsketch":       ingest.HistogramKindDatadogDDSketch,
		"latency.gk":             ingest.HistogramKindDatadogGKArray,
		"latency.raw":            ingest.HistogramKindRawBounded,
		"latency.summary":        ingest.HistogramKindOTLPSummary,
		"latency.dd-summary":     ingest.HistogramKindDatadogSummary,
		"latency.legacy":         ingest.HistogramKindLegacyTotals,
		"latency.legacy-summary": ingest.HistogramKindOTLPSummary,
	}
	for name, wantKind := range wantKinds {
		metric, ok := byName[name]
		if !ok || metric.Histogram == nil || metric.Histogram.Kind != wantKind {
			t.Fatalf("metric %q not preserved with kind %q: %+v", name, wantKind, metric)
		}
	}
	explicit := byName["latency.explicit"]
	if explicit.Histogram.Sum == nil || *explicit.Histogram.Sum != 4 ||
		explicit.Histogram.Min == nil || *explicit.Histogram.Min != 0 ||
		!reflect.DeepEqual(explicit.Histogram.ExplicitBounds, []float64{0, 2, 5}) ||
		explicit.StartTime == nil || !explicit.StartTime.Equal(startBefore) {
		t.Fatalf("explicit distribution metadata not preserved: %+v", explicit)
	}
	exponential := byName["latency.exponential"].Histogram
	if exponential.Sum != nil || exponential.Scale != 0 || exponential.ZeroCount != 1 ||
		exponential.Positive == nil || !reflect.DeepEqual(exponential.Positive.BucketCounts, []uint64{1}) {
		t.Fatalf("exponential distribution metadata not preserved: %+v", exponential)
	}
	legacy := byName["latency.legacy"].Histogram
	if legacy.Count != 0 || legacy.Sum == nil || *legacy.Sum != 0 || legacy.Min == nil || *legacy.Min != 0 {
		t.Fatalf("legacy totals-only distribution changed: %+v", legacy)
	}
	legacySummary := byName["latency.legacy-summary"]
	if legacySummary.Histogram.Sum == nil || *legacySummary.Histogram.Sum != 0 ||
		!reflect.DeepEqual(legacySummary.Histogram.QuantileValues, []ingest.QuantileValue{{Quantile: 0.99, Value: 3.5}}) {
		t.Fatalf("legacy summary generated attributes not reconstructed: %+v", legacySummary)
	}

	nextDay, err := engine.QueryMetrics(ctx, QueryParams{
		Start: afterMidnight.Truncate(time.Hour), End: afterMidnight.Add(time.Hour), Limit: 100,
	})
	if err != nil || len(nextDay) != 5 {
		t.Fatalf("next-day partition query = %d rows, %v", len(nextDay), err)
	}
	if s3.Bucket == "" {
		var filesAfter []string
		for _, ts := range []time.Time{beforeMidnight, afterMidnight} {
			partDir := filepath.Join(dataPath, "main", "metrics",
				fmt.Sprintf("year=%d", ts.Year()), fmt.Sprintf("month=%d", int(ts.Month())), fmt.Sprintf("day=%d", ts.Day()))
			files, _ := filepath.Glob(filepath.Join(partDir, "*.parquet"))
			filesAfter = append(filesAfter, files...)
		}
		slices.Sort(filesAfter)
		if !reflect.DeepEqual(filesAfter, filesBefore) {
			t.Fatalf("catalog reopen migrated Parquet files: before=%v after=%v", filesBefore, filesAfter)
		}
	}
}

func TestMetricGeneratedAttributesExcludedFromStreamDimensions(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = engine.Close() }()
	start := time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC)
	metrics := []ingest.MetricPoint{
		{
			Name: "requests", ServiceName: "api", Type: "sum", Timestamp: start.Add(-time.Second), Value: 10,
			AggregationTemporality: "CUMULATIVE", IsMonotonic: true,
			Attributes: map[string]string{"route": "/orders", "histogram.count": "2"},
		},
		{
			Name: "requests", ServiceName: "api", Type: "sum", Timestamp: start.Add(time.Second), Value: 15,
			AggregationTemporality: "CUMULATIVE", IsMonotonic: true,
			Attributes: map[string]string{"route": "/orders", "histogram.count": "9", "summary.quantile.0.99": "3"},
		},
	}
	if err := engine.InsertMetrics(t.Context(), metrics); err != nil {
		t.Fatal(err)
	}
	plan := aggregate.Plan{
		Spec:  aggregate.Spec{Signal: "metrics", Name: "requests", Agg: "sum", Shape: "timeseries"},
		Start: start,
		End:   start.Add(10 * time.Second),
		Step:  time.Second,
	}
	result, err := engine.Aggregate(t.Context(), plan)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	series := result.(aggregate.Timeseries)
	if len(series.Series) != 1 || len(series.Series[0].Values) < 2 ||
		series.Series[0].Values[1] == nil || *series.Series[0].Values[1] != 5 {
		t.Fatalf("generated attributes split cumulative stream: %+v", series)
	}
	keys, err := engine.QuerySuggestions(t.Context(), "metrics", "requests", true, nil, start.Add(-time.Minute), start.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys, []string{"route"}) {
		t.Fatalf("attribute suggestions = %v, want ordinary dimensions only", keys)
	}
}

func TestDuckLakeEngineReopenIdempotency(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	catPath := filepath.Join(tmp, "catalog.ducklake")
	dataPath := filepath.Join(tmp, "ducklake_data")

	eng1, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catPath,
		DataPath:    dataPath,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine(1): %v", err)
	}

	ts1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := eng1.InsertSpans(ctx, []ingest.Span{{
		TraceID: "t1", SpanID: "s1", ServiceName: "svc-a", Name: "op1", Kind: "SERVER",
		StartTime: ts1, EndTime: ts1.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK",
	}}); err != nil {
		t.Fatalf("InsertSpans(1): %v", err)
	}
	if err := eng1.Close(); err != nil {
		t.Fatalf("Close(1): %v", err)
	}

	// Verify day-partitioned Parquet file layout exists on disk.
	partDir := filepath.Join(dataPath, "main", "spans", "year=2026", "month=3", "day=1")
	entries, err := os.ReadDir(partDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected partitioned Parquet files in %s, err=%v entries=%v", partDir, err, entries)
	}

	// Reopen on the same catalog & data directory.
	eng2, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catPath,
		DataPath:    dataPath,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine(2): %v", err)
	}
	defer func() { _ = eng2.Close() }()

	ts2 := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	if err := eng2.InsertSpans(ctx, []ingest.Span{{
		TraceID: "t2", SpanID: "s2", ServiceName: "svc-b", Name: "op2", Kind: "SERVER",
		StartTime: ts2, EndTime: ts2.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK",
	}}); err != nil {
		t.Fatalf("InsertSpans(2): %v", err)
	}

	spans, err := eng2.QuerySpans(ctx, QueryParams{Limit: 10})
	if err != nil {
		t.Fatalf("QuerySpans after reopen: %v", err)
	}
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans after reopen, got %d", len(spans))
	}
}

func TestDuckLakeRetentionCompactionExpireCleanup(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	catPath := filepath.Join(tmp, "catalog.ducklake")
	dataPath := filepath.Join(tmp, "ducklake_data")

	now := time.Now().UTC().Truncate(time.Second)
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        catPath,
		DataPath:           dataPath,
		Retention:          30 * 24 * time.Hour,
		SnapshotExpireAge:  time.Second,
		CompactionMinFiles: 4,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	defer func() { _ = engine.Close() }()

	oldWholeDay := now.Add(-40 * 24 * time.Hour)
	// Put one span before and one after the exact 30d retention cutoff on the same UTC day to trigger a delete file + rewrite.
	cutoff := now.Add(-30 * 24 * time.Hour)
	cutoffDayStart := time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.UTC)
	offset := time.Hour
	// Keep both spans on the cutoff's UTC day even when the test runs within 2h of midnight.
	if sinceStart := cutoff.Sub(cutoffDayStart); sinceStart < 2*time.Hour || sinceStart > 22*time.Hour {
		offset = 2 * time.Minute
	}
	cutoffDayBefore := cutoff.Add(-offset)
	cutoffDayAfter := cutoff.Add(offset)
	recentDay := now.Add(-24 * time.Hour).Truncate(24 * time.Hour).Add(10 * time.Hour)

	// Old whole-day data across all 3 signals.
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "old-w", SpanID: "s-old-w", ServiceName: "old-svc", Name: "op", Kind: "SERVER", StartTime: oldWholeDay, EndTime: oldWholeDay.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK"},
			{TraceID: "split-old", SpanID: "s-split-old", ServiceName: "split-svc", Name: "op", Kind: "SERVER", StartTime: cutoffDayBefore, EndTime: cutoffDayBefore.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK"},
			{TraceID: "split-keep", SpanID: "s-split-keep", ServiceName: "split-svc", Name: "op", Kind: "SERVER", StartTime: cutoffDayAfter, EndTime: cutoffDayAfter.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK"},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "m", ServiceName: "old-svc", Type: "gauge", Timestamp: oldWholeDay, Value: 1},
			{Name: "m", ServiceName: "recent-svc", Type: "gauge", Timestamp: recentDay, Value: 2},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: oldWholeDay, ServiceName: "old-svc", Severity: "INFO", Body: "old"},
			{Timestamp: recentDay, ServiceName: "recent-svc", Severity: "INFO", Body: "keep"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch initial: %v", err)
	}

	// Write 4 separate small batches on recentDay to verify compaction reduces files.
	for i := range 4 {
		ts := recentDay.Add(time.Duration(i) * time.Minute)
		if err := engine.InsertSpans(ctx, []ingest.Span{{
			TraceID: fmt.Sprintf("rec-%d", i), SpanID: fmt.Sprintf("s-rec-%d", i),
			ServiceName: "recent-svc", Name: "op", Kind: "SERVER",
			StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK",
		}}); err != nil {
			t.Fatalf("InsertSpans recent batch %d: %v", i, err)
		}
	}

	recentPartDir := filepath.Join(dataPath, "main", "spans",
		fmt.Sprintf("year=%d", recentDay.Year()),
		fmt.Sprintf("month=%d", int(recentDay.Month())),
		fmt.Sprintf("day=%d", recentDay.Day()),
	)
	beforeCompact, err := os.ReadDir(recentPartDir)
	if err != nil {
		t.Fatalf("readdir before compact: %v", err)
	}
	if len(beforeCompact) != 4 {
		t.Fatalf("expected 4 Parquet files before compaction, got %d", len(beforeCompact))
	}

	// Pass maintNow slightly in the future so snapshots just created are older than SnapshotExpireAge (1s).
	maintNow := now.Add(30 * time.Second)
	report, err := engine.RunMaintenance(ctx, maintNow)
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}

	if report.SpansDeleted != 2 || report.MetricsDeleted != 1 || report.LogsDeleted != 1 {
		t.Fatalf("unexpected delete counts: %+v", report)
	}
	if report.FilesRewritten == 0 {
		t.Fatalf("expected FilesRewritten > 0 after partial-day delete, got %+v", report)
	}
	if report.FilesMerged < 4 {
		t.Fatalf("expected FilesMerged >= 4, got %+v", report)
	}
	if report.SnapshotsExpired == 0 {
		t.Fatalf("expected SnapshotsExpired > 0, got %+v", report)
	}
	if report.FilesCleaned == 0 {
		t.Fatalf("expected FilesCleaned > 0, got %+v", report)
	}

	// Compaction + cleanup should leave exactly 1 compacted Parquet file in recentPartDir.
	afterCompact, err := os.ReadDir(recentPartDir)
	if err != nil {
		t.Fatalf("readdir after compact: %v", err)
	}
	if len(afterCompact) != 1 {
		t.Fatalf("expected 1 compacted Parquet file in %s after cleanup, got %d", recentPartDir, len(afterCompact))
	}

	// Old whole-day partition should have 0 Parquet files left after cleanup.
	oldPartDir := filepath.Join(dataPath, "main", "spans",
		fmt.Sprintf("year=%d", oldWholeDay.Year()),
		fmt.Sprintf("month=%d", int(oldWholeDay.Month())),
		fmt.Sprintf("day=%d", oldWholeDay.Day()),
	)
	if oldEntries, err := os.ReadDir(oldPartDir); err == nil && len(oldEntries) != 0 {
		t.Fatalf("expected 0 files in expired partition %s, got %d", oldPartDir, len(oldEntries))
	}

	// Verify surviving rows.
	spans, err := engine.QuerySpans(ctx, QueryParams{Limit: 20})
	if err != nil {
		t.Fatalf("QuerySpans after maintenance: %v", err)
	}
	if len(spans) != 5 {
		t.Fatalf("expected 5 surviving spans, got %d", len(spans))
	}
}

func TestDuckLakeRetentionDisabledWhenZero(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(tmp, "catalog.ducklake"),
		DataPath:    filepath.Join(tmp, "data"),
		Retention:   0,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	defer func() { _ = engine.Close() }()

	veryOld := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "ancient", SpanID: "s-anc", ServiceName: "svc", Name: "op", Kind: "SERVER",
		StartTime: veryOld, EndTime: veryOld.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK",
	}}); err != nil {
		t.Fatal(err)
	}

	report, err := engine.RunMaintenance(ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if report.SpansDeleted != 0 || report.MetricsDeleted != 0 || report.LogsDeleted != 0 {
		t.Fatalf("expected 0 deletes when Retention=0, got %+v", report)
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 1 {
		t.Fatalf("expected ancient span preserved, err=%v len=%d", err, len(spans))
	}
}

func TestDuckLakeCatalogBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	catPath := filepath.Join(tmp, "catalog.ducklake")
	dataPath := filepath.Join(tmp, "ducklake_data")
	store := newMemObjectStore()

	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        catPath,
		DataPath:           dataPath,
		Retention:          30 * 24 * time.Hour,
		CatalogBackupStore: store,
		CatalogBackupKey:   "telemetry/_catalog/catalog.ducklake",
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	defer func() { _ = engine.Close() }()

	ts := time.Now().UTC().Add(-time.Hour)
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "bk-1", SpanID: "sbk-1", ServiceName: "checkout", Name: "pay", Kind: "SERVER",
		StartTime: ts, EndTime: ts.Add(5 * time.Millisecond), DurationMs: 5, StatusCode: "OK",
	}}); err != nil {
		t.Fatal(err)
	}

	report, err := engine.RunMaintenance(ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if !report.CatalogBackedUp || report.CatalogBackupKey != "telemetry/_catalog/catalog.ducklake" {
		t.Fatalf("expected catalog backup metadata in report, got %+v", report)
	}

	// Original engine must still be attached and writable/readable after DETACH -> copy -> re-ATTACH.
	if err := engine.InsertLogs(ctx, []ingest.LogRecord{{
		Timestamp: ts, ServiceName: "checkout", Severity: "INFO", Body: "post-backup",
	}}); err != nil {
		t.Fatalf("InsertLogs after backup: %v", err)
	}

	// Restore backed-up catalog to a new path and open a fresh DuckLakeEngine.
	rc, err := store.GetObject(ctx, report.CatalogBackupKey)
	if err != nil {
		t.Fatalf("GetObject backup: %v", err)
	}
	restoredPath := filepath.Join(tmp, "restored", "catalog.ducklake")
	if err := os.MkdirAll(filepath.Dir(restoredPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(restoredPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(f, rc); err != nil {
		_ = f.Close()
		_ = rc.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	_ = rc.Close()

	restoredEngine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: restoredPath,
		DataPath:    dataPath,
	})
	if err != nil {
		t.Fatalf("open restored DuckLakeEngine: %v", err)
	}
	defer func() { _ = restoredEngine.Close() }()

	spans, err := restoredEngine.QuerySpans(ctx, QueryParams{Service: "checkout"})
	if err != nil {
		t.Fatalf("QuerySpans from restored catalog: %v", err)
	}
	if len(spans) != 1 || spans[0].TraceID != "bk-1" {
		t.Fatalf("unexpected restored spans: %+v", spans)
	}
}
