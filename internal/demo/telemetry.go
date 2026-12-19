package demo

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

type telemetryDataset struct {
	Metrics []ingest.MetricPoint
	Spans   []ingest.Span
	Logs    []ingest.LogRecord
}

var httpLatencyBounds = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500}

type traceLink struct {
	traceID     string
	spanID      string
	service     string
	operation   string
	ts          time.Time
	hasError    bool
	errorMsg    string
	orderID     string
	provider    string
	statusCode  string
	durationMs  float64
}

func generateTelemetry(now time.Time, window time.Duration, rng *rand.Rand) telemetryDataset {
	end := now.UTC().Truncate(time.Second)
	start := end.Add(-window)

	metrics := generateMetrics(start, end, rng)
	spans, links := generateTraces(start, end, rng)
	logs := generateLogs(start, end, links, rng)

	return telemetryDataset{
		Metrics: metrics,
		Spans:   spans,
		Logs:    logs,
	}
}

// trafficMultiplier returns a diurnal load curve plus realistic micro-incidents
// so dashboards immediately show realistic patterns and anomalies.
func trafficFactor(ts, end time.Time) float64 {
	elapsed := end.Sub(ts)
	hours := elapsed.Hours()
	wave := 0.85 + 0.25*math.Sin(hours*math.Pi/6.0) + 0.1*math.Cos(hours*math.Pi/2.0)
	return math.Max(0.45, wave)
}

func paymentIncidentIntensity(ts, end time.Time) float64 {
	// Peak ~32 minutes ago so the default 1h view clearly captures a payment latency/error spike.
	ageMin := end.Sub(ts).Minutes()
	dist := (ageMin - 32.0) / 8.0
	return math.Exp(-dist * dist)
}

func inventorySurgeIntensity(ts, end time.Time) float64 {
	// Peak ~2.5h ago.
	ageMin := end.Sub(ts).Minutes()
	dist := (ageMin - 150.0) / 22.0
	return math.Exp(-dist * dist)
}

func catalogCacheDipIntensity(ts, end time.Time) float64 {
	// Peak ~4.5h ago.
	ageMin := end.Sub(ts).Minutes()
	dist := (ageMin - 270.0) / 20.0
	return math.Exp(-dist * dist)
}

func generateMetrics(start, end time.Time, rng *rand.Rand) []ingest.MetricPoint {
	const step = time.Minute
	steps := int(end.Sub(start)/step) + 1
	if steps < 2 {
		steps = 2
	}

	// Pre-size roughly 48 streams * steps.
	points := make([]ingest.MetricPoint, 0, steps*48)

	type httpServiceCfg struct {
		service  string
		baseRPS  float64
		baseP50  float64
		errBase  float64
		routes   []string
		methods  []string
		statuses []string
	}
	httpCfgs := []httpServiceCfg{
		{
			service:  "storefront-gateway",
			baseRPS:  145,
			baseP50:  22,
			errBase:  1.4,
			routes:   []string{"/api/v1/products/search", "/api/v1/checkout"},
			methods:  []string{"GET", "POST"},
			statuses: []string{"500", "429"},
		},
		{
			service:  "catalog-service",
			baseRPS:  210,
			baseP50:  14,
			errBase:  0.8,
			routes:   []string{"/products", "/search"},
			methods:  []string{"GET", "GET"},
			statuses: []string{"500", "503"},
		},
		{
			service:  "checkout-service",
			baseRPS:  58,
			baseP50:  42,
			errBase:  0.9,
			routes:   []string{"/checkout", "/cart/items"},
			methods:  []string{"POST", "POST"},
			statuses: []string{"500", "502"},
		},
		{
			service:  "payments-service",
			baseRPS:  36,
			baseP50:  68,
			errBase:  0.7,
			routes:   []string{"/authorize", "/capture"},
			methods:  []string{"POST", "POST"},
			statuses: []string{"502", "503"},
		},
	}

	// Track cumulative counters across the window.
	cumRequests := make(map[string]float64)
	cumInventoryJobs := map[string]float64{
		"reservations": 4200,
		"restock":      1600,
	}

	type runtimeCfg struct {
		service string
		runtime string
		region  string
		arch    string
		cpuBase float64
		memBase float64
	}
	runtimes := []runtimeCfg{
		{service: "storefront-gateway", runtime: "node", region: "us-east-1", arch: "amd64", cpuBase: 14, memBase: 340},
		{service: "catalog-service", runtime: "go", region: "us-east-1", arch: "arm64", cpuBase: 11, memBase: 260},
		{service: "checkout-service", runtime: "go", region: "us-east-1", arch: "arm64", cpuBase: 13, memBase: 310},
		{service: "payments-service", runtime: "rust", region: "us-east-1", arch: "amd64", cpuBase: 9, memBase: 190},
		{service: "inventory-worker", runtime: "python", region: "us-east-1", arch: "amd64", cpuBase: 16, memBase: 420},
	}

	type dbPoolCfg struct {
		service string
		system  string
		pool    string
		base    float64
	}
	dbPools := []dbPoolCfg{
		{service: "catalog-service", system: "postgresql", pool: "read-replica", base: 18},
		{service: "checkout-service", system: "postgresql", pool: "primary", base: 14},
		{service: "payments-service", system: "postgresql", pool: "ledger", base: 9},
		{service: "inventory-worker", system: "redis", pool: "reservations", base: 11},
	}

	windowStart := start

	for i := 0; i < steps; i++ {
		ts := start.Add(time.Duration(i) * step)
		if ts.After(end) {
			break
		}
		intervalStart := ts.Add(-step)
		tf := trafficFactor(ts, end)
		paySpike := paymentIncidentIntensity(ts, end)
		invSurge := inventorySurgeIntensity(ts, end)
		cacheDip := catalogCacheDipIntensity(ts, end)

		// 1-3. HTTP request count (cumulative), error count (delta), request duration (histogram)
		for _, cfg := range httpCfgs {
			svcSpike := 1.0
			latBoost := 1.0
			errBoost := 1.0
			switch cfg.service {
			case "payments-service":
				errBoost = 1.0 + 14.0*paySpike
				latBoost = 1.0 + 4.5*paySpike
			case "checkout-service":
				errBoost = 1.0 + 7.5*paySpike
				latBoost = 1.0 + 2.8*paySpike
			case "storefront-gateway":
				errBoost = 1.0 + 4.0*paySpike
				latBoost = 1.0 + 1.9*paySpike
			case "catalog-service":
				latBoost = 1.0 + 1.6*cacheDip
				errBoost = 1.0 + 2.2*cacheDip
			}

			for rIdx, route := range cfg.routes {
				streamKey := cfg.service + "|" + route
				deltaReq := math.Round((cfg.baseRPS * tf * svcSpike * (0.55 - 0.1*float64(rIdx)) * 60.0) * (0.9 + 0.2*rng.Float64()))
				cumRequests[streamKey] += deltaReq
				sCopy := windowStart
				points = append(points, ingest.MetricPoint{
					Name:                   "http.server.request.count",
					ServiceName:            cfg.service,
					Type:                   "sum",
					Timestamp:              ts,
					StartTime:              &sCopy,
					Value:                  cumRequests[streamKey],
					Unit:                   "1",
					AggregationTemporality: "CUMULATIVE",
					IsMonotonic:            true,
					ScopeName:              "duckparq.demo.http",
					ScopeVersion:           "1.0.0",
					Attributes: map[string]string{
						"http.route":          route,
						"http.request.method": cfg.methods[rIdx],
					},
				})

				errCode := cfg.statuses[rIdx]
				errVal := math.Max(1, math.Round(cfg.errBase*tf*errBoost*(0.6+0.8*rng.Float64())))
				eStart := intervalStart
				points = append(points, ingest.MetricPoint{
					Name:                   "http.server.error.count",
					ServiceName:            cfg.service,
					Type:                   "sum",
					Timestamp:              ts,
					StartTime:              &eStart,
					Value:                  errVal,
					Unit:                   "1",
					AggregationTemporality: "DELTA",
					IsMonotonic:            true,
					ScopeName:              "duckparq.demo.http",
					ScopeVersion:           "1.0.0",
					Attributes: map[string]string{
						"http.route":       route,
						"http.status_code": errCode,
					},
				})
			}

			histSamples := max(20, int(math.Round(cfg.baseRPS*tf*2.0)))
			hist := sampleLatencyHistogram(histSamples, cfg.baseP50*latBoost, rng)
			hStart := intervalStart
			points = append(points, ingest.MetricPoint{
				Name:                   "http.server.request.duration",
				ServiceName:            cfg.service,
				Type:                   "histogram",
				Timestamp:              ts,
				StartTime:              &hStart,
				Value:                  *hist.Sum / float64(hist.Count),
				Unit:                   "ms",
				AggregationTemporality: "DELTA",
				ScopeName:              "duckparq.demo.http",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"http.scheme": "https",
				},
				Histogram: hist,
			})
		}

		// 4-5. System CPU & Memory gauges across all 5 services.
		for _, rt := range runtimes {
			cpuSpike := 0.0
			memSpike := 0.0
			switch rt.service {
			case "payments-service":
				cpuSpike = 8.0 * paySpike
				memSpike = 45.0 * paySpike
			case "inventory-worker":
				cpuSpike = 9.0 * invSurge
				memSpike = 85.0 * invSurge
			case "catalog-service":
				cpuSpike = 6.0 * cacheDip
			}
			cpuVal := round2(math.Min(95, math.Max(3, rt.cpuBase*tf+cpuSpike+(rng.Float64()-0.5)*2.5)))
			points = append(points, ingest.MetricPoint{
				Name:         "system.cpu.utilization",
				ServiceName:  rt.service,
				Type:         "gauge",
				Timestamp:    ts,
				Value:        cpuVal,
				Unit:         "%",
				ScopeName:    "duckparq.demo.runtime",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"cloud.region": rt.region,
					"host.arch":    rt.arch,
				},
			})

			memVal := round2(rt.memBase + 25*tf + memSpike + (rng.Float64()-0.5)*14.0)
			points = append(points, ingest.MetricPoint{
				Name:         "process.memory.usage",
				ServiceName:  rt.service,
				Type:         "gauge",
				Timestamp:    ts,
				Value:        memVal,
				Unit:         "MiB",
				ScopeName:    "duckparq.demo.runtime",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"runtime": rt.runtime,
				},
			})
		}

		// 6. DB connection pool usage.
		for _, pool := range dbPools {
			boost := 0.0
			if pool.service == "payments-service" {
				boost = 12 * paySpike
			} else if pool.service == "inventory-worker" {
				boost = 10 * invSurge
			}
			val := math.Round(math.Max(2, pool.base*tf+boost+(rng.Float64()-0.5)*3))
			points = append(points, ingest.MetricPoint{
				Name:         "db.client.connections.usage",
				ServiceName:  pool.service,
				Type:         "gauge",
				Timestamp:    ts,
				Value:        val,
				Unit:         "1",
				ScopeName:    "duckparq.demo.db",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"db.system": pool.system,
					"pool":      pool.pool,
				},
			})
		}

		// 7. E-Commerce orders completed by payment method.
		orderRates := map[string]float64{
			"card":      26,
			"apple_pay": 14,
			"upi":       9,
		}
		for method, base := range orderRates {
			val := math.Max(1, math.Round(base*tf*(1.0-0.25*paySpike)*(0.85+0.3*rng.Float64())))
			oStart := intervalStart
			points = append(points, ingest.MetricPoint{
				Name:                   "ecommerce.orders.completed",
				ServiceName:            "checkout-service",
				Type:                   "sum",
				Timestamp:              ts,
				StartTime:              &oStart,
				Value:                  val,
				Unit:                   "1",
				AggregationTemporality: "DELTA",
				IsMonotonic:            true,
				ScopeName:              "duckparq.demo.business",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"payment.method": method,
				},
			})
		}

		// 8. E-Commerce revenue USD by channel.
		for _, ch := range []struct {
			name string
			base float64
		}{
			{name: "web", base: 2450},
			{name: "mobile", base: 1780},
		} {
			val := round2(math.Max(50, ch.base*tf*(1.0-0.2*paySpike)*(0.85+0.3*rng.Float64())))
			rStart := intervalStart
			points = append(points, ingest.MetricPoint{
				Name:                   "ecommerce.revenue.usd",
				ServiceName:            "checkout-service",
				Type:                   "sum",
				Timestamp:              ts,
				StartTime:              &rStart,
				Value:                  val,
				Unit:                   "USD",
				AggregationTemporality: "DELTA",
				IsMonotonic:            true,
				ScopeName:              "duckparq.demo.business",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"channel": ch.name,
				},
			})
		}

		// 9. Active carts gauge on storefront-gateway.
		for _, ch := range []struct {
			name string
			base float64
		}{
			{name: "web", base: 420},
			{name: "mobile", base: 310},
		} {
			val := math.Round(ch.base*tf + (rng.Float64()-0.5)*35)
			points = append(points, ingest.MetricPoint{
				Name:         "ecommerce.cart.active",
				ServiceName:  "storefront-gateway",
				Type:         "gauge",
				Timestamp:    ts,
				Value:        val,
				Unit:         "1",
				ScopeName:    "duckparq.demo.business",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"channel": ch.name,
				},
			})
		}

		// 10. Payment authorization duration histogram by provider.
		for _, prov := range []struct {
			name    string
			baseP50 float64
			spike   float64
		}{
			{name: "stripe", baseP50: 55, spike: 4.8},
			{name: "adyen", baseP50: 72, spike: 1.8},
		} {
			hist := sampleLatencyHistogram(45, prov.baseP50*(1.0+prov.spike*paySpike), rng)
			pStart := intervalStart
			points = append(points, ingest.MetricPoint{
				Name:                   "ecommerce.payment.auth.duration",
				ServiceName:            "payments-service",
				Type:                   "histogram",
				Timestamp:              ts,
				StartTime:              &pStart,
				Value:                  *hist.Sum / float64(hist.Count),
				Unit:                   "ms",
				AggregationTemporality: "DELTA",
				ScopeName:              "duckparq.demo.payments",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"provider": prov.name,
				},
				Histogram: hist,
			})
		}

		// 11. Payment declines by reason.
		for _, reason := range []struct {
			name string
			base float64
			mult float64
		}{
			{name: "insufficient_funds", base: 3.2, mult: 1.2},
			{name: "fraud_check", base: 1.4, mult: 1.5},
			{name: "gateway_timeout", base: 0.6, mult: 18.0},
		} {
			val := math.Max(1, math.Round(reason.base*tf*(1.0+reason.mult*paySpike)*(0.6+0.8*rng.Float64())))
			dStart := intervalStart
			points = append(points, ingest.MetricPoint{
				Name:                   "ecommerce.payment.declines",
				ServiceName:            "payments-service",
				Type:                   "sum",
				Timestamp:              ts,
				StartTime:              &dStart,
				Value:                  val,
				Unit:                   "1",
				AggregationTemporality: "DELTA",
				IsMonotonic:            true,
				ScopeName:              "duckparq.demo.payments",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"reason": reason.name,
				},
			})
		}

		// 12. Catalog cache hit ratio.
		for _, cache := range []struct {
			name string
			base float64
		}{
			{name: "product-detail", base: 47.5},
			{name: "search-index", base: 43.0},
		} {
			val := round2(math.Max(15, math.Min(49.5, cache.base-14.0*cacheDip+(rng.Float64()-0.5)*2.0)))
			points = append(points, ingest.MetricPoint{
				Name:         "ecommerce.catalog.cache.hit_ratio",
				ServiceName:  "catalog-service",
				Type:         "gauge",
				Timestamp:    ts,
				Value:        val,
				Unit:         "%",
				ScopeName:    "duckparq.demo.catalog",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"cache": cache.name,
				},
			})
		}

		// 13-14. Inventory queue depth & cumulative jobs processed.
		for _, queue := range []struct {
			name    string
			depth   float64
			jobRate float64
		}{
			{name: "reservations", depth: 28, jobRate: 185},
			{name: "restock", depth: 14, jobRate: 62},
		} {
			depthVal := math.Round(math.Max(2, queue.depth*tf*(1.0+4.2*invSurge)+(rng.Float64()-0.5)*6))
			points = append(points, ingest.MetricPoint{
				Name:         "ecommerce.inventory.queue.depth",
				ServiceName:  "inventory-worker",
				Type:         "gauge",
				Timestamp:    ts,
				Value:        depthVal,
				Unit:         "1",
				ScopeName:    "duckparq.demo.inventory",
				ScopeVersion: "1.0.0",
				Attributes: map[string]string{
					"queue": queue.name,
				},
			})

			cumInventoryJobs[queue.name] += math.Round(queue.jobRate * tf * (0.85 + 0.3*rng.Float64()))
			jStart := windowStart
			points = append(points, ingest.MetricPoint{
				Name:                   "ecommerce.inventory.jobs.processed",
				ServiceName:            "inventory-worker",
				Type:                   "sum",
				Timestamp:              ts,
				StartTime:              &jStart,
				Value:                  cumInventoryJobs[queue.name],
				Unit:                   "1",
				AggregationTemporality: "CUMULATIVE",
				IsMonotonic:            true,
				ScopeName:              "duckparq.demo.inventory",
				ScopeVersion:           "1.0.0",
				Attributes: map[string]string{
					"queue": queue.name,
				},
			})
		}
	}

	return points
}

// sampleLatencyHistogram builds a well-formed OTLP explicit histogram with
// populated Min, Max, Sum, and Count so percentile & weighted_mean queries
// execute cleanly without open-bucket warnings.
func sampleLatencyHistogram(count int, medianMs float64, rng *rand.Rand) *ingest.HistogramData {
	counts := make([]uint64, len(httpLatencyBounds)+1)
	var sum, minVal, maxVal float64
	for i := 0; i < count; i++ {
		// Log-normal-ish sample centered near medianMs.
		u := rng.NormFloat64()*0.72 + math.Log(math.Max(2.0, medianMs))
		v := math.Exp(u)
		if v < 0.8 {
			v = 0.8
		}
		if v > 4200 {
			v = 4200
		}
		if i == 0 || v < minVal {
			minVal = v
		}
		if i == 0 || v > maxVal {
			maxVal = v
		}
		sum += v

		bucket := len(httpLatencyBounds)
		for bIdx, bound := range httpLatencyBounds {
			if v <= bound {
				bucket = bIdx
				break
			}
		}
		counts[bucket]++
	}
	minRounded := round2(minVal)
	maxRounded := round2(maxVal)
	// Keep explicit bounds clamped consistently with rounded min/max.
	if counts[0] > 0 && minRounded >= httpLatencyBounds[0] {
		minRounded = httpLatencyBounds[0] - 0.5
	}
	lastBound := httpLatencyBounds[len(httpLatencyBounds)-1]
	if counts[len(counts)-1] > 0 && maxRounded < lastBound {
		maxRounded = lastBound + 10
	}
	sumRounded := round2(sum)
	return &ingest.HistogramData{
		Kind:           ingest.HistogramKindOTLPExplicit,
		Count:          uint64(count),
		Sum:            &sumRounded,
		Min:            &minRounded,
		Max:            &maxRounded,
		ExplicitBounds: append([]float64(nil), httpLatencyBounds...),
		BucketCounts:   counts,
	}
}

func generateTraces(start, end time.Time, rng *rand.Rand) ([]ingest.Span, []traceLink) {
	totalDur := end.Sub(start)
	// Allocate ~600 traces, weighted heavier in the most recent 90 minutes so
	// the default Traces view is rich while covering the full 12h window.
	const totalTraces = 600
	spans := make([]ingest.Span, 0, totalTraces*4)
	links := make([]traceLink, 0, totalTraces*2)

	for i := 0; i < totalTraces; i++ {
		var ts time.Time
		if i < 240 {
			// Last 90 minutes.
			offset := time.Duration(rng.Float64() * float64(min(90*time.Minute, totalDur)))
			ts = end.Add(-offset)
		} else {
			offset := time.Duration(rng.Float64() * float64(totalDur))
			ts = start.Add(offset)
		}
		if ts.After(end.Add(-2 * time.Second)) {
			ts = end.Add(-2 * time.Second)
		}
		if ts.Before(start) {
			ts = start
		}

		paySpike := paymentIncidentIntensity(ts, end)
		invSurge := inventorySurgeIntensity(ts, end)
		cacheDip := catalogCacheDipIntensity(ts, end)

		traceID := randomHex(rng, 16)
		flowPick := rng.Float64()
		orderID := fmt.Sprintf("ord_%06d", 100000+rng.IntN(899999))
		provider := "stripe"
		if rng.Float64() < 0.35 {
			provider = "adyen"
		}

		switch {
		case flowPick < 0.40:
			// Checkout flow (5 spans across all 5 services)
			errProb := 0.05 + 0.25*paySpike
			isErr := rng.Float64() < errProb
			rootID := randomHex(rng, 8)
			checkoutID := randomHex(rng, 8)
			catalogID := randomHex(rng, 8)
			payID := randomHex(rng, 8)
			invID := randomHex(rng, 8)

			catMs := round2(10 + rng.Float64()*22*(1+1.5*cacheDip))
			payMs := round2(45 + rng.Float64()*95*(1+5.0*paySpike))
			invMs := round2(12 + rng.Float64()*25*(1+2.0*invSurge))
			checkoutMs := round2(catMs + payMs + invMs + 8 + rng.Float64()*12)
			rootMs := round2(checkoutMs + 4 + rng.Float64()*8)

			rootStatus := "OK"
			payStatus := "OK"
			statusCode := "200"
			errMsg := ""
			var payEvents []ingest.SpanEvent
			if isErr {
				rootStatus = "ERROR"
				payStatus = "ERROR"
				statusCode = "502"
				errMsg = "upstream payment gateway timeout after 1500ms"
				payEvents = []ingest.SpanEvent{{
					Timestamp: ts.Add(time.Duration((catMs + payMs) * float64(time.Millisecond))),
					Name:      "exception",
					Attributes: map[string]string{
						"exception.type":    "PaymentGatewayTimeoutError",
						"exception.message": errMsg,
						"payment.provider":  provider,
					},
				}}
			}

			spans = append(spans,
				makeSpan(traceID, rootID, "", "storefront-gateway", "POST /api/v1/checkout", "SERVER", ts, rootMs, rootStatus, errMsg, map[string]string{
					"http.request.method":      "POST",
					"http.route":               "/api/v1/checkout",
					"http.response.status_code": statusCode,
					"order.id":                 orderID,
				}, nil),
				makeSpan(traceID, checkoutID, rootID, "checkout-service", "POST /api/v1/checkout", "SERVER", ts.Add(2*time.Millisecond), checkoutMs, rootStatus, errMsg, map[string]string{
					"order.id":       orderID,
					"payment.method": "card",
				}, nil),
				makeSpan(traceID, catalogID, checkoutID, "catalog-service", "grpc.catalog/ValidateCartPrices", "CLIENT", ts.Add(5*time.Millisecond), catMs, "OK", "", map[string]string{
					"rpc.system": "grpc",
					"cache.hit":  fmt.Sprintf("%t", cacheDip < 0.4),
				}, nil),
				makeSpan(traceID, payID, checkoutID, "payments-service", "POST /authorize", "CLIENT", ts.Add(time.Duration((6+catMs)*float64(time.Millisecond))), payMs, payStatus, errMsg, map[string]string{
					"payment.provider":          provider,
					"http.response.status_code": statusCode,
					"order.id":                  orderID,
				}, payEvents),
				makeSpan(traceID, invID, checkoutID, "inventory-worker", "queue.publish/reservations", "PRODUCER", ts.Add(time.Duration((7+catMs+payMs)*float64(time.Millisecond))), invMs, "OK", "", map[string]string{
					"messaging.destination.name": "reservations",
					"order.id":                   orderID,
				}, nil),
			)
			links = append(links, traceLink{
				traceID:    traceID,
				spanID:     payID,
				service:    "payments-service",
				operation:  "POST /authorize",
				ts:         ts.Add(time.Duration((6 + catMs) * float64(time.Millisecond))),
				hasError:   isErr,
				errorMsg:   errMsg,
				orderID:    orderID,
				provider:   provider,
				statusCode: statusCode,
				durationMs: payMs,
			})

		case flowPick < 0.72:
			// Product search flow (3 spans)
			isErr := rng.Float64() < (0.02 + 0.08*cacheDip)
			rootID := randomHex(rng, 8)
			catID := randomHex(rng, 8)
			dbID := randomHex(rng, 8)

			dbMs := round2(6 + rng.Float64()*18*(1+2.2*cacheDip))
			catMs := round2(dbMs + 4 + rng.Float64()*8)
			rootMs := round2(catMs + 3 + rng.Float64()*6)
			status := "OK"
			httpCode := "200"
			errMsg := ""
			var dbEvents []ingest.SpanEvent
			if isErr {
				status = "ERROR"
				httpCode = "503"
				errMsg = "search index replica read timeout"
				dbEvents = []ingest.SpanEvent{{
					Timestamp: ts.Add(time.Duration(dbMs * float64(time.Millisecond))),
					Name:      "exception",
					Attributes: map[string]string{
						"exception.type":    "ReplicaTimeoutError",
						"exception.message": errMsg,
					},
				}}
			}
			spans = append(spans,
				makeSpan(traceID, rootID, "", "storefront-gateway", "GET /api/v1/products/search", "SERVER", ts, rootMs, status, errMsg, map[string]string{
					"http.request.method":       "GET",
					"http.route":                "/api/v1/products/search",
					"http.response.status_code": httpCode,
				}, nil),
				makeSpan(traceID, catID, rootID, "catalog-service", "GET /search", "SERVER", ts.Add(2*time.Millisecond), catMs, status, errMsg, map[string]string{
					"http.route": "/search",
				}, nil),
				makeSpan(traceID, dbID, catID, "catalog-service", "SELECT products FROM catalog_replica", "CLIENT", ts.Add(4*time.Millisecond), dbMs, status, errMsg, map[string]string{
					"db.system": "postgresql",
				}, dbEvents),
			)
			if isErr || rng.Float64() < 0.25 {
				links = append(links, traceLink{
					traceID:    traceID,
					spanID:     catID,
					service:    "catalog-service",
					operation:  "GET /search",
					ts:         ts.Add(2 * time.Millisecond),
					hasError:   isErr,
					errorMsg:   errMsg,
					statusCode: httpCode,
					durationMs: catMs,
				})
			}

		case flowPick < 0.88:
			// Cart item mutation (3 spans)
			rootID := randomHex(rng, 8)
			chkID := randomHex(rng, 8)
			catID := randomHex(rng, 8)
			catMs := round2(7 + rng.Float64()*14)
			chkMs := round2(catMs + 6 + rng.Float64()*10)
			rootMs := round2(chkMs + 3 + rng.Float64()*5)
			spans = append(spans,
				makeSpan(traceID, rootID, "", "storefront-gateway", "POST /api/v1/cart/items", "SERVER", ts, rootMs, "OK", "", map[string]string{
					"http.request.method":       "POST",
					"http.route":                "/api/v1/cart/items",
					"http.response.status_code": "200",
				}, nil),
				makeSpan(traceID, chkID, rootID, "checkout-service", "POST /cart/items", "SERVER", ts.Add(2*time.Millisecond), chkMs, "OK", "", map[string]string{
					"http.route": "/cart/items",
				}, nil),
				makeSpan(traceID, catID, chkID, "catalog-service", "GET /products/sku", "CLIENT", ts.Add(4*time.Millisecond), catMs, "OK", "", map[string]string{
					"http.route": "/products/sku",
				}, nil),
			)

		default:
			// Background inventory reconciliation (2 spans)
			isErr := rng.Float64() < (0.04 + 0.12*invSurge)
			rootID := randomHex(rng, 8)
			dbID := randomHex(rng, 8)
			dbMs := round2(15 + rng.Float64()*35*(1+2.5*invSurge))
			rootMs := round2(dbMs + 10 + rng.Float64()*20)
			status := "OK"
			errMsg := ""
			var events []ingest.SpanEvent
			if isErr {
				status = "ERROR"
				errMsg = "warehouse stock lock contention"
				events = []ingest.SpanEvent{{
					Timestamp: ts.Add(time.Duration(dbMs * float64(time.Millisecond))),
					Name:      "exception",
					Attributes: map[string]string{
						"exception.type":    "LockTimeoutError",
						"exception.message": errMsg,
					},
				}}
			}
			spans = append(spans,
				makeSpan(traceID, rootID, "", "inventory-worker", "inventory.reconcile_batch", "CONSUMER", ts, rootMs, status, errMsg, map[string]string{
					"messaging.destination.name": "reservations",
					"warehouse.id":               fmt.Sprintf("wh-us-%d", 1+rng.IntN(3)),
				}, nil),
				makeSpan(traceID, dbID, rootID, "inventory-worker", "UPSERT inventory_levels", "CLIENT", ts.Add(4*time.Millisecond), dbMs, status, errMsg, map[string]string{
					"db.system": "postgresql",
				}, events),
			)
			if isErr || rng.Float64() < 0.3 {
				links = append(links, traceLink{
					traceID:    traceID,
					spanID:     rootID,
					service:    "inventory-worker",
					operation:  "inventory.reconcile_batch",
					ts:         ts,
					hasError:   isErr,
					errorMsg:   errMsg,
					statusCode: "500",
					durationMs: rootMs,
				})
			}
		}
	}

	return spans, links
}

func makeSpan(
	traceID, spanID, parentSpanID, service, name, kind string,
	start time.Time, durationMs float64,
	statusCode, statusMessage string,
	attrs map[string]string, events []ingest.SpanEvent,
) ingest.Span {
	end := start.Add(time.Duration(durationMs * float64(time.Millisecond)))
	return ingest.Span{
		TraceID:       traceID,
		SpanID:        spanID,
		ParentSpanID:  parentSpanID,
		ServiceName:   service,
		Name:          name,
		Kind:          kind,
		StartTime:     start.UTC(),
		EndTime:       end.UTC(),
		DurationMs:    durationMs,
		StatusCode:    statusCode,
		StatusMessage: statusMessage,
		ScopeName:     "duckparq.demo.tracer",
		ScopeVersion:  "1.0.0",
		Attributes:    attrs,
		Events:        events,
	}
}

func generateLogs(start, end time.Time, links []traceLink, rng *rand.Rand) []ingest.LogRecord {
	totalDur := end.Sub(start)
	logs := make([]ingest.LogRecord, 0, 3800)

	// 1. Emit trace-correlated logs so trace <-> log drill-downs work in the UI.
	for _, link := range links {
		if link.hasError {
			logs = append(logs, ingest.LogRecord{
				Timestamp:      link.ts.UTC(),
				ServiceName:    link.service,
				Severity:       "ERROR",
				SeverityNumber: 17,
				Body:           fmt.Sprintf("%s failed: %s (duration=%.1fms)", link.operation, link.errorMsg, link.durationMs),
				TraceID:        link.traceID,
				SpanID:         link.spanID,
				EventName:      "request.failed",
				ScopeName:      "duckparq.demo.logger",
				ScopeVersion:   "1.0.0",
				Attributes: map[string]string{
					"order.id":         link.orderID,
					"payment.provider": link.provider,
					"http.status_code": link.statusCode,
					"retry.attempt":    fmt.Sprintf("%d", 1+rng.IntN(3)),
				},
			})
			// Companion gateway WARN log sharing the same trace_id.
			logs = append(logs, ingest.LogRecord{
				Timestamp:      link.ts.Add(2 * time.Millisecond).UTC(),
				ServiceName:    "storefront-gateway",
				Severity:       "WARN",
				SeverityNumber: 13,
				Body:           fmt.Sprintf("upstream error returned for %s (%s)", link.operation, link.statusCode),
				TraceID:        link.traceID,
				SpanID:         link.spanID,
				EventName:      "gateway.upstream_error",
				ScopeName:      "duckparq.demo.logger",
				ScopeVersion:   "1.0.0",
				Attributes: map[string]string{
					"http.status_code": link.statusCode,
					"order.id":         link.orderID,
				},
			})
		} else {
			logs = append(logs, ingest.LogRecord{
				Timestamp:      link.ts.UTC(),
				ServiceName:    link.service,
				Severity:       "INFO",
				SeverityNumber: 9,
				Body:           fmt.Sprintf("completed %s in %.1fms", link.operation, link.durationMs),
				TraceID:        link.traceID,
				SpanID:         link.spanID,
				EventName:      "request.completed",
				ScopeName:      "duckparq.demo.logger",
				ScopeVersion:   "1.0.0",
				Attributes: map[string]string{
					"order.id":         link.orderID,
					"payment.provider": link.provider,
					"http.status_code": "200",
				},
			})
		}
	}

	// 2. Emit structured operational logs across all 5 services.
	type logTemplate struct {
		service string
		sev     string
		sevNum  int32
		event   string
		body    func(*rand.Rand) string
		attrs   func(*rand.Rand) map[string]string
		weight  int
	}

	templates := []logTemplate{
		{
			service: "storefront-gateway",
			sev:     "INFO",
			sevNum:  9,
			event:   "http.access",
			weight:  24,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("handled GET /api/v1/products/search 200 in %dms", 12+r.IntN(45))
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"http.status_code": "200", "region": "us-east-1"}
			},
		},
		{
			service: "storefront-gateway",
			sev:     "WARN",
			sevNum:  13,
			event:   "rate_limit.near_threshold",
			weight:  4,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("client burst reached 85%% of edge quota on /api/v1/checkout")
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"http.status_code": "429", "http.route": "/api/v1/checkout"}
			},
		},
		{
			service: "storefront-gateway",
			sev:     "ERROR",
			sevNum:  17,
			event:   "gateway.timeout",
			weight:  2,
			body: func(r *rand.Rand) string {
				return "edge request aborted: checkout-service upstream deadline exceeded"
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"http.status_code": "504", "http.route": "/api/v1/checkout"}
			},
		},
		{
			service: "catalog-service",
			sev:     "DEBUG",
			sevNum:  5,
			event:   "cache.lookup",
			weight:  14,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("cache lookup sku=SKU-%04d hit=true", 1000+r.IntN(9000))
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"sku": fmt.Sprintf("SKU-%04d", 1000+r.IntN(9000)), "cache": "product-detail"}
			},
		},
		{
			service: "catalog-service",
			sev:     "ERROR",
			sevNum:  17,
			event:   "catalog.replica_lag",
			weight:  2,
			body: func(r *rand.Rand) string {
				return "read replica query failed: canceling statement due to lock timeout"
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"db.system": "postgresql", "pool": "read-replica"}
			},
		},
		{
			service: "checkout-service",
			sev:     "INFO",
			sevNum:  9,
			event:   "order.placed",
			weight:  18,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("order ord_%06d committed total=$%.2f", 100000+r.IntN(899999), 24.50+r.Float64()*180.0)
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"order.id": fmt.Sprintf("ord_%06d", 100000+r.IntN(899999)), "payment.method": "card"}
			},
		},
		{
			service: "checkout-service",
			sev:     "ERROR",
			sevNum:  17,
			event:   "checkout.payment_failed",
			weight:  3,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("checkout saga rolled back after payment decline ord_%06d", 100000+r.IntN(899999))
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"http.status_code": "502", "retry.attempt": "2"}
			},
		},
		{
			service: "payments-service",
			sev:     "INFO",
			sevNum:  9,
			event:   "payment.authorized",
			weight:  16,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("authorized charge via stripe in %dms", 38+r.IntN(65))
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"payment.provider": "stripe", "http.status_code": "200"}
			},
		},
		{
			service: "payments-service",
			sev:     "WARN",
			sevNum:  13,
			event:   "payment.retry",
			weight:  5,
			body: func(r *rand.Rand) string {
				return "retrying payment authorization against fallback acquirer adyen"
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"payment.provider": "adyen", "retry.attempt": "1"}
			},
		},
		{
			service: "payments-service",
			sev:     "ERROR",
			sevNum:  17,
			event:   "payment.gateway_timeout",
			weight:  3,
			body: func(r *rand.Rand) string {
				return "stripe /v1/payment_intents timed out after 1500ms; circuit breaker half-open"
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"payment.provider": "stripe", "http.status_code": "502"}
			},
		},
		{
			service: "inventory-worker",
			sev:     "INFO",
			sevNum:  9,
			event:   "inventory.batch_reconciled",
			weight:  14,
			body: func(r *rand.Rand) string {
				return fmt.Sprintf("reconciled %d SKU reservations for warehouse wh-us-%d", 25+r.IntN(120), 1+r.IntN(3))
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"warehouse.id": fmt.Sprintf("wh-us-%d", 1+r.IntN(3)), "queue": "reservations"}
			},
		},
		{
			service: "inventory-worker",
			sev:     "ERROR",
			sevNum:  17,
			event:   "inventory.lock_timeout",
			weight:  2,
			body: func(r *rand.Rand) string {
				return "failed to acquire row lock on sku reservation batch; requeuing job"
			},
			attrs: func(r *rand.Rand) map[string]string {
				return map[string]string{"warehouse.id": "wh-us-2", "retry.attempt": "2"}
			},
		},
	}

	totalWeight := 0
	for _, tpl := range templates {
		totalWeight += tpl.weight
	}

	const extraLogs = 3200
	for i := 0; i < extraLogs; i++ {
		var ts time.Time
		if i < 900 {
			ts = end.Add(-time.Duration(rng.Float64() * float64(min(time.Hour, totalDur))))
		} else {
			ts = start.Add(time.Duration(rng.Float64() * float64(totalDur)))
		}
		if ts.After(end) {
			ts = end
		}

		pick := rng.IntN(totalWeight)
		acc := 0
		chosen := templates[0]
		for _, tpl := range templates {
			acc += tpl.weight
			if pick < acc {
				chosen = tpl
				break
			}
		}

		logs = append(logs, ingest.LogRecord{
			Timestamp:      ts.UTC(),
			ServiceName:    chosen.service,
			Severity:       chosen.sev,
			SeverityNumber: chosen.sevNum,
			Body:           chosen.body(rng),
			EventName:      chosen.event,
			ScopeName:      "duckparq.demo.logger",
			ScopeVersion:   "1.0.0",
			Attributes:     chosen.attrs(rng),
		})
	}

	// Ensure every service has at least one recent ERROR log inside the last 1h
	// so the Error Logs by Service widget is always rich right after seeding.
	for idx, svc := range demoServices {
		logs = append(logs, ingest.LogRecord{
			Timestamp:      end.Add(-time.Duration(5+idx*7) * time.Minute).UTC(),
			ServiceName:    svc.name,
			Severity:       "ERROR",
			SeverityNumber: 17,
			Body:           fmt.Sprintf("%s periodic health probe observed transient upstream error", svc.name),
			EventName:      "service.transient_error",
			ScopeName:      "duckparq.demo.logger",
			ScopeVersion:   "1.0.0",
			Attributes:     map[string]string{"http.status_code": "502"},
		})
	}

	return logs
}

func randomHex(rng *rand.Rand, numBytes int) string {
	const hexDigits = "0123456789abcdef"
	buf := make([]byte, numBytes*2)
	for i := range buf {
		buf[i] = hexDigits[rng.IntN(16)]
	}
	return string(buf)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
