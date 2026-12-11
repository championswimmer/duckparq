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
	"strings"
	"sync"
	"testing"
	"time"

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

	logs, err := engine.QueryLogs(ctx, QueryParams{Severity: "error"})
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
		CatalogPath:       catPath,
		DataPath:          dataPath,
		Retention:         30 * 24 * time.Hour,
		SnapshotExpireAge: time.Second,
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
