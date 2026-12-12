package storage

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

const (
	fixtureBatches = 100
	fixtureObjects = fixtureBatches * 3
)

type serviceDiscoveryFixture struct {
	s3          *mockS3Server
	catalogPath string
	start       time.Time
	end         time.Time
}

func newServiceDiscoveryFixture(tb testing.TB, name string, historyDays int) serviceDiscoveryFixture {
	tb.Helper()
	s3 := newMockS3Server(tb, "benchmark-"+name)
	tmp := tb.TempDir()
	catalogPath := filepath.Join(tmp, "catalog.ducklake")
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalogPath,
		S3:          s3.s3Config("telemetry"),
		Retention:   365 * 24 * time.Hour,
	})
	if err != nil {
		tb.Fatalf("NewDuckLakeEngine: %v", err)
	}

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < fixtureBatches+historyDays; i++ {
		ts := start.Add(time.Duration(i) * time.Minute)
		if i >= fixtureBatches {
			ts = start.AddDate(0, 0, -(i - fixtureBatches + 1))
		}
		service := "service-a"
		if i%2 == 1 {
			service = "service-b"
		}
		if err := engine.FlushBatch(context.Background(), fixtureBatch(i, service, ts)); err != nil {
			_ = engine.Close()
			tb.Fatalf("FlushBatch(%d): %v", i, err)
		}
	}
	if err := engine.Close(); err != nil {
		tb.Fatalf("close fixture engine: %v", err)
	}
	objects := s3.keys("telemetry/main/")
	if want := (fixtureBatches + historyDays) * 3; len(objects) != want {
		tb.Fatalf("fixture objects = %d, want %d", len(objects), want)
	}
	return serviceDiscoveryFixture{
		s3:          s3,
		catalogPath: catalogPath,
		start:       start,
		end:         start.Add(time.Duration(fixtureBatches) * time.Minute),
	}
}

func fixtureBatch(i int, service string, ts time.Time) ingest.Batch {
	traceID := fmt.Sprintf("trace-%03d", i)
	spanID := fmt.Sprintf("span-%03d", i)
	return ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: traceID, SpanID: spanID, ServiceName: service, Name: "fixture-op",
			Kind: "SERVER", StartTime: ts, EndTime: ts.Add(time.Millisecond),
			DurationMs: 1, StatusCode: "OK",
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "fixture.requests", ServiceName: service, Type: "sum",
			Timestamp: ts, Value: float64(i + 1), Unit: "request",
		}},
		Logs: []ingest.LogRecord{{
			Timestamp: ts, ServiceName: service, Severity: "INFO",
			Body: "fixture log", TraceID: traceID, SpanID: spanID,
		}},
	}
}

func (f serviceDiscoveryFixture) open(tb testing.TB) *DuckLakeEngine {
	tb.Helper()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: f.catalogPath,
		S3:          f.s3.s3Config("telemetry"),
		Retention:   365 * 24 * time.Hour,
	})
	if err != nil {
		tb.Fatalf("NewDuckLakeEngine: %v", err)
	}
	return engine
}

func TestMockS3ServiceDiscovery300ObjectFixture(t *testing.T) {
	fixture := newServiceDiscoveryFixture(t, "fixture", 0)
	if got := len(fixture.s3.keys("telemetry/main/")); got != fixtureObjects {
		t.Fatalf("fixture objects = %d, want %d", got, fixtureObjects)
	}
	fixture.s3.setLatency(time.Millisecond)

	engine := fixture.open(t)
	params := QueryParams{Limit: 1000}
	fixture.s3.resetCounters()
	seen, err := engine.ServiceLastSeen(t.Context(), params)
	if err != nil {
		t.Fatalf("first ServiceLastSeen: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("first services = %v", seen)
	}
	cold := fixture.s3.counters()
	t.Logf("300-object cold counters: %+v", cold)

	fixture.s3.resetCounters()
	release, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seen, err = engine.ServiceLastSeen(t.Context(), params)
	release()
	if err != nil {
		t.Fatalf("unrelated-read ServiceLastSeen: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("warm services = %v", seen)
	}
	warm := fixture.s3.counters()
	t.Logf("300-object warm counters: %+v", warm)
	t.Logf("300-object service index diagnostics: %+v", engine.Diagnostics().ServiceIndex)
	if cold.GET != 0 || cold.UniqueGET != 0 || cold.GETBytes != 0 {
		t.Fatalf("valid reopened index read telemetry objects: %+v", cold)
	}
	if warm.GET != 0 || warm.UniqueGET != 0 || warm.GETBytes != 0 || warm.LIST != 0 || cold.LIST != 0 {
		t.Fatalf("unexpected fixture counters: cold=%+v warm=%+v", cold, warm)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("close warm engine: %v", err)
	}

	reopened := fixture.open(t)
	defer func() { _ = reopened.Close() }()
	finalMinute := fixture.end.Add(-time.Minute)
	fixture.s3.resetCounters()
	seen, err = reopened.ServiceLastSeen(t.Context(), QueryParams{
		Start: finalMinute,
		End:   fixture.end,
		Limit: 1,
	})
	if err != nil {
		t.Fatalf("reopened final-minute ServiceLastSeen: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("final-minute services = %v, want one", seen)
	}
	final := fixture.s3.counters()
	t.Logf("300-object reopened final-minute counters: %+v", final)
	if final.GET != 3 || final.UniqueGET != 3 || final.GETBytes == 0 || final.LIST != 0 {
		t.Fatalf("unexpected reopened counters: %+v", final)
	}
}

func TestMockS3InvalidIndexConcurrentDiscoveryScans300ObjectsOnce(t *testing.T) {
	fixture := newServiceDiscoveryFixture(t, "coalesced-rebuild", 0)
	if err := os.Remove(fixture.catalogPath + ".service-index.json"); err != nil {
		t.Fatal(err)
	}
	engine := fixture.open(t)
	t.Cleanup(func() { _ = engine.Close() })

	started := make(chan struct{})
	release := make(chan struct{})
	var scans atomic.Int64
	engine.serviceDiscoveryHook = func(ctx context.Context) error {
		if scans.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	fixture.s3.resetCounters()
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
			if err == nil && len(seen) != 2 {
				err = fmt.Errorf("services = %v", seen)
			}
			results <- err
		}()
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initiating exact fallback did not start")
	}
	time.Sleep(20 * time.Millisecond)
	if got := scans.Load(); got != 1 {
		t.Fatalf("concurrent full scans = %d, want 1", got)
	}
	diag := engine.Diagnostics().ServiceIndex
	if !diag.Rebuilding || diag.Rebuilds != 0 {
		t.Fatalf("index before owner publication = %+v", diag)
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	diag = engine.Diagnostics().ServiceIndex
	if !diag.Valid || diag.Rebuilds != 1 || diag.RebuildErrs != 0 {
		t.Fatalf("coalesced rebuild diagnostics = %+v", diag)
	}
	counters := fixture.s3.counters()
	if counters.GET != fixtureObjects || counters.UniqueGET != fixtureObjects || counters.LIST != 0 {
		t.Fatalf("duplicate coalesced S3 scan: %+v", counters)
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("completed full scans = %d, want 1", got)
	}
	seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{Service: "service-a"})
	if err != nil || len(seen) != 1 || seen["service-a"].IsZero() {
		t.Fatalf("exact indexed filter = %v, %v", seen, err)
	}
}

func BenchmarkDuckLakeS3ServiceDiscovery(b *testing.B) {
	fixture := newServiceDiscoveryFixture(b, "services", 9)
	fixture.s3.setLatency(time.Millisecond)

	b.Run("cold_reopen", func(b *testing.B) {
		samples := make([]time.Duration, 0, b.N)
		fixture.s3.resetCounters()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			start := time.Now()
			engine := fixture.open(b)
			_, err := engine.ServiceLastSeen(context.Background(), QueryParams{Limit: 1000})
			elapsed := time.Since(start)
			if err != nil {
				b.Fatal(err)
			}
			if err := engine.Close(); err != nil {
				b.Fatal(err)
			}
			samples = append(samples, elapsed)
		}
		finalizeS3Benchmark(b.StopTimer, fixture.s3.counters, samples, func(samples []time.Duration, counters mockS3Counters) {
			reportS3Benchmark(b, samples, counters)
		})
	})

	b.Run("warm", func(b *testing.B) {
		engine := fixture.open(b)
		defer func() { _ = engine.Close() }()
		if _, err := engine.ServiceLastSeen(context.Background(), QueryParams{Limit: 1000}); err != nil {
			b.Fatal(err)
		}
		fixture.s3.resetCounters()
		samples := make([]time.Duration, 0, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			start := time.Now()
			_, err := engine.ServiceLastSeen(context.Background(), QueryParams{Limit: 1000})
			samples = append(samples, time.Since(start))
			if err != nil {
				b.Fatal(err)
			}
		}
		finalizeS3Benchmark(b.StopTimer, fixture.s3.counters, samples, func(samples []time.Duration, counters mockS3Counters) {
			reportS3Benchmark(b, samples, counters)
		})
	})

	b.Run("concurrent_dashboard_reads", func(b *testing.B) {
		engine := fixture.open(b)
		defer func() { _ = engine.Close() }()
		params := QueryParams{
			Start: fixture.end.Add(-time.Minute),
			End:   fixture.end,
			Limit: 100,
		}
		fixture.s3.resetCounters()
		var mu sync.Mutex
		samples := make([]time.Duration, 0, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				start := time.Now()
				_, err := engine.QueryMetrics(context.Background(), params)
				elapsed := time.Since(start)
				if err != nil {
					b.Error(err)
					return
				}
				mu.Lock()
				samples = append(samples, elapsed)
				mu.Unlock()
			}
		})
		finalizeS3Benchmark(b.StopTimer, fixture.s3.counters, samples, func(samples []time.Duration, counters mockS3Counters) {
			reportS3Benchmark(b, samples, counters)
		})
	})
}

func BenchmarkDuckLakeS3Flush(b *testing.B) {
	s3 := newMockS3Server(b, "benchmark-flush")
	s3.setLatency(time.Millisecond)
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(b.TempDir(), "catalog.ducklake"),
		S3:          s3.s3Config("telemetry"),
		Retention:   365 * 24 * time.Hour,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = engine.Close() }()

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	samples := make([]time.Duration, 0, b.N)
	s3.resetCounters()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		begin := time.Now()
		err := engine.FlushBatch(context.Background(), fixtureBatch(i, "flush-service", start.Add(time.Duration(i)*time.Minute)))
		samples = append(samples, time.Since(begin))
		if err != nil {
			b.Fatal(err)
		}
	}
	finalizeS3Benchmark(b.StopTimer, s3.counters, samples, func(samples []time.Duration, counters mockS3Counters) {
		reportS3Benchmark(b, samples, counters)
	})
}

func TestFinalizeS3BenchmarkStopsTimerBeforeSnapshotAndReport(t *testing.T) {
	var events []string
	finalizeS3Benchmark(
		func() { events = append(events, "stop") },
		func() mockS3Counters {
			events = append(events, "snapshot")
			return mockS3Counters{}
		},
		[]time.Duration{time.Millisecond},
		func([]time.Duration, mockS3Counters) {
			events = append(events, "report")
		},
	)
	if got := strings.Join(events, ","); got != "stop,snapshot,report" {
		t.Fatalf("benchmark finalization order = %s", got)
	}
}

func TestS3BenchmarkMetricsKeepUniqueCardinalityTotal(t *testing.T) {
	metrics := s3BenchmarkMetrics(
		[]time.Duration{2 * time.Millisecond, 4 * time.Millisecond},
		mockS3Counters{
			GET: 6, UniqueGET: 5, GETBytes: 30,
			HEAD: 2, LIST: 4, UniqueListPrefixes: 3,
			PUT: 8, PUTBytes: 40,
			Multipart: 10, MultipartBytes: 50,
			MultipartInitiates: 2, MultipartParts: 4,
			MultipartCompletes: 3, MultipartAborts: 1,
		},
	)
	if metrics["unique-get-total"] != 5 || metrics["unique-list-prefixes-total"] != 3 {
		t.Fatalf("unique cardinality metrics = %+v", metrics)
	}
	if _, divided := metrics["unique-get/op"]; divided {
		t.Fatalf("unique GET must not be reported as per-iteration: %+v", metrics)
	}
	if _, old := metrics["unique-list-total"]; old {
		t.Fatalf("ambiguous unique LIST metric remains: %+v", metrics)
	}
	want := map[string]float64{
		"get/op": 3, "get-bytes/op": 15, "head/op": 1, "list/op": 2,
		"put/op": 4, "put-bytes/op": 20,
		"multipart/op": 5, "multipart-bytes/op": 25,
		"multipart-initiate/op": 1, "multipart-part/op": 2,
		"multipart-complete/op": 1.5, "multipart-abort/op": 0.5,
	}
	for name, expected := range want {
		if metrics[name] != expected {
			t.Fatalf("%s = %v, want %v", name, metrics[name], expected)
		}
	}
}

func reportS3Benchmark(b *testing.B, samples []time.Duration, counters mockS3Counters) {
	b.Helper()
	for name, value := range s3BenchmarkMetrics(samples, counters) {
		b.ReportMetric(value, name)
	}
}

func finalizeS3Benchmark(
	stopTimer func(),
	snapshot func() mockS3Counters,
	samples []time.Duration,
	report func([]time.Duration, mockS3Counters),
) {
	stopTimer()
	report(samples, snapshot())
}

func s3BenchmarkMetrics(samples []time.Duration, counters mockS3Counters) map[string]float64 {
	metrics := map[string]float64{}
	if len(samples) == 0 {
		return metrics
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	percentile := func(p float64) time.Duration {
		index := int(math.Ceil(float64(len(sorted))*p)) - 1
		index = max(0, min(index, len(sorted)-1))
		return sorted[index]
	}
	metrics["samples"] = float64(len(samples))
	metrics["p50-ns"] = float64(percentile(0.50).Nanoseconds())
	metrics["p95-ns"] = float64(percentile(0.95).Nanoseconds())
	ops := float64(len(samples))
	metrics["get/op"] = float64(counters.GET) / ops
	metrics["get-bytes/op"] = float64(counters.GETBytes) / ops
	metrics["head/op"] = float64(counters.HEAD) / ops
	metrics["list/op"] = float64(counters.LIST) / ops
	metrics["put/op"] = float64(counters.PUT) / ops
	metrics["put-bytes/op"] = float64(counters.PUTBytes) / ops
	metrics["multipart/op"] = float64(counters.Multipart) / ops
	metrics["multipart-bytes/op"] = float64(counters.MultipartBytes) / ops
	metrics["multipart-initiate/op"] = float64(counters.MultipartInitiates) / ops
	metrics["multipart-part/op"] = float64(counters.MultipartParts) / ops
	metrics["multipart-complete/op"] = float64(counters.MultipartCompletes) / ops
	metrics["multipart-abort/op"] = float64(counters.MultipartAborts) / ops
	metrics["unique-get-total"] = float64(counters.UniqueGET)
	metrics["unique-list-prefixes-total"] = float64(counters.UniqueListPrefixes)
	return metrics
}
