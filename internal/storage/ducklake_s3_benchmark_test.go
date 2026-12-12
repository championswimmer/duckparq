package storage

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sync"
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
	seen, err = engine.ServiceLastSeen(t.Context(), params)
	if err != nil {
		t.Fatalf("warm ServiceLastSeen: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("warm services = %v", seen)
	}
	warm := fixture.s3.counters()
	t.Logf("300-object warm counters: %+v", warm)
	if cold.GET != fixtureObjects || cold.UniqueGET != fixtureObjects || cold.GETBytes == 0 {
		t.Fatalf("cold fixture did not record object reads: %+v", cold)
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
		reportS3Benchmark(b, samples, fixture.s3.counters())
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
		reportS3Benchmark(b, samples, fixture.s3.counters())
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
		reportS3Benchmark(b, samples, fixture.s3.counters())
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
	reportS3Benchmark(b, samples, s3.counters())
}

func reportS3Benchmark(b *testing.B, samples []time.Duration, counters mockS3Counters) {
	b.Helper()
	if len(samples) == 0 {
		return
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	percentile := func(p float64) time.Duration {
		index := int(math.Ceil(float64(len(sorted))*p)) - 1
		index = max(0, min(index, len(sorted)-1))
		return sorted[index]
	}
	b.ReportMetric(float64(len(samples)), "samples")
	b.ReportMetric(float64(percentile(0.50).Nanoseconds()), "p50-ns")
	b.ReportMetric(float64(percentile(0.95).Nanoseconds()), "p95-ns")
	ops := float64(len(samples))
	b.ReportMetric(float64(counters.GET)/ops, "get/op")
	b.ReportMetric(float64(counters.UniqueGET)/ops, "unique-get/op")
	b.ReportMetric(float64(counters.GETBytes)/ops, "get-bytes/op")
	b.ReportMetric(float64(counters.HEAD)/ops, "head/op")
	b.ReportMetric(float64(counters.LIST)/ops, "list/op")
	b.ReportMetric(float64(counters.UniqueLIST)/ops, "unique-list/op")
}
