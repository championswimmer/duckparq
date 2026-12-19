package demo

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/dashboards"
)

type dashboardSeed struct {
	input   dashboards.DashboardInput
	widgets []dashboards.WidgetInput
}

func unitPtr(u string) *string { return &u }

func rangeRaw(preset string) json.RawMessage {
	return json.RawMessage(`"` + preset + `"`)
}

func seedDashboards(ctx context.Context, store *dashboards.Store) (int, int, error) {
	ecommerceTags := map[string]string{"project": "ecommerce"}

	specs := []dashboardSeed{
		{
			input: dashboards.DashboardInput{
				Name:         "E-Commerce Platform Overview",
				Tags:         ecommerceTags,
				DefaultRange: "6h",
			},
			widgets: []dashboards.WidgetInput{
				{
					Title: "Orders Completed",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.orders.completed",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "Gross Revenue (USD)",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.revenue.usd",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("USD"),
						Operation:              "delta_total",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "HTTP Server Errors",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "http.server.error.count",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "Request Throughput by Service",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "http.server.request.count",
						MetricType:             "sum",
						AggregationTemporality: "CUMULATIVE",
						Unit:                   unitPtr("1"),
						Operation:              "throughput",
						GroupBy:                "service_name",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "HTTP Latency p95 by Service",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "http.server.request.duration",
						MetricType:             "histogram",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("ms"),
						Operation:              "histogram_p95",
						GroupBy:                "service_name",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "Orders by Payment Method",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.orders.completed",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						GroupBy:                "payment.method",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "Top Erroring Services",
					Kind:  "table",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "http.server.error.count",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						GroupBy:                "service_name",
						Range:                  rangeRaw("6h"),
					},
				},
			},
		},
		{
			input: dashboards.DashboardInput{
				Name:         "Payments & Checkout Reliability",
				Tags:         ecommerceTags,
				DefaultRange: "1h",
			},
			widgets: []dashboards.WidgetInput{
				{
					Title: "Checkout Traces",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal: "spans",
						Name:   "POST /api/v1/checkout",
						Agg:    "count",
						Range:  rangeRaw("1h"),
					},
				},
				{
					Title: "Payment Auth p99 Latency",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.payment.auth.duration",
						MetricType:             "histogram",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("ms"),
						Operation:              "histogram_p99",
						Range:                  rangeRaw("1h"),
					},
				},
				{
					Title: "Payment Declines",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.payment.declines",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						Range:                  rangeRaw("1h"),
					},
				},
				{
					Title: "Payment Auth p95 by Provider",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.payment.auth.duration",
						MetricType:             "histogram",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("ms"),
						Operation:              "histogram_p95",
						GroupBy:                "provider",
						Range:                  rangeRaw("1h"),
					},
				},
				{
					Title: "Payment Declines by Reason",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.payment.declines",
						MetricType:             "sum",
						AggregationTemporality: "DELTA",
						Unit:                   unitPtr("1"),
						Operation:              "delta_total",
						GroupBy:                "reason",
						Range:                  rangeRaw("1h"),
					},
				},
				{
					Title: "Checkout Span Duration p95",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:  "spans",
						Name:    "POST /api/v1/checkout",
						Agg:     "p95",
						GroupBy: "service_name",
						Range:   rangeRaw("1h"),
					},
				},
				{
					Title: "Error Logs by Service",
					Kind:  "table",
					Width: "half",
					Query: aggregate.Spec{
						Signal:  "logs",
						Name:    "ERROR",
						Agg:     "count",
						GroupBy: "service_name",
						Range:   rangeRaw("1h"),
					},
				},
			},
		},
		{
			input: dashboards.DashboardInput{
				Name:         "Infrastructure & Fleet Resources",
				Tags:         ecommerceTags,
				DefaultRange: "6h",
			},
			widgets: []dashboards.WidgetInput{
				{
					Title: "Avg Fleet CPU",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "system.cpu.utilization",
						MetricType: "gauge",
						Unit:       unitPtr("%"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Avg Service Memory",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "process.memory.usage",
						MetricType: "gauge",
						Unit:       unitPtr("MiB"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Active DB Connections",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "db.client.connections.usage",
						MetricType: "gauge",
						Unit:       unitPtr("1"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "CPU Utilization by Service",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "system.cpu.utilization",
						MetricType: "gauge",
						Unit:       unitPtr("%"),
						Operation:  "gauge_level",
						GroupBy:    "service_name",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Memory Usage by Service",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "process.memory.usage",
						MetricType: "gauge",
						Unit:       unitPtr("MiB"),
						Operation:  "gauge_level",
						GroupBy:    "service_name",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "CPU Utilization by Tier Tag",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "system.cpu.utilization",
						MetricType: "gauge",
						Unit:       unitPtr("%"),
						Operation:  "gauge_level",
						GroupBy:    "tag:tier",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "DB Pool Usage by Service",
					Kind:  "table",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "db.client.connections.usage",
						MetricType: "gauge",
						Unit:       unitPtr("1"),
						Operation:  "gauge_level",
						GroupBy:    "service_name",
						Range:      rangeRaw("6h"),
					},
				},
			},
		},
		{
			input: dashboards.DashboardInput{
				Name:         "Catalog, Cart & Inventory Worker",
				Tags:         ecommerceTags,
				DefaultRange: "6h",
			},
			widgets: []dashboards.WidgetInput{
				{
					Title: "Active Shopping Carts",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "ecommerce.cart.active",
						MetricType: "gauge",
						Unit:       unitPtr("1"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Catalog Cache Hit Ratio",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "ecommerce.catalog.cache.hit_ratio",
						MetricType: "gauge",
						Unit:       unitPtr("%"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Inventory Queue Depth",
					Kind:  "stat",
					Width: "third",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "ecommerce.inventory.queue.depth",
						MetricType: "gauge",
						Unit:       unitPtr("1"),
						Operation:  "gauge_level",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Inventory Queue Depth by Queue",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "ecommerce.inventory.queue.depth",
						MetricType: "gauge",
						Unit:       unitPtr("1"),
						Operation:  "gauge_level",
						GroupBy:    "queue",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Inventory Jobs Throughput",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:                 "metrics",
						Name:                   "ecommerce.inventory.jobs.processed",
						MetricType:             "sum",
						AggregationTemporality: "CUMULATIVE",
						Unit:                   unitPtr("1"),
						Operation:              "throughput",
						GroupBy:                "queue",
						Range:                  rangeRaw("6h"),
					},
				},
				{
					Title: "Catalog Cache Hit Ratio by Cache",
					Kind:  "line",
					Width: "half",
					Query: aggregate.Spec{
						Signal:     "metrics",
						Name:       "ecommerce.catalog.cache.hit_ratio",
						MetricType: "gauge",
						Unit:       unitPtr("%"),
						Operation:  "gauge_level",
						GroupBy:    "cache",
						Range:      rangeRaw("6h"),
					},
				},
				{
					Title: "Spans by Service",
					Kind:  "table",
					Width: "half",
					Query: aggregate.Spec{
						Signal:  "spans",
						Agg:     "count",
						GroupBy: "service_name",
						Range:   rangeRaw("6h"),
					},
				},
			},
		},
	}

	widgetCount := 0
	for _, spec := range specs {
		d, err := store.SaveDashboard(ctx, 0, spec.input)
		if err != nil {
			return 0, 0, fmt.Errorf("create dashboard %q: %w", spec.input.Name, err)
		}
		for _, w := range spec.widgets {
			if _, err := store.SaveWidget(ctx, d.ID, 0, w); err != nil {
				return 0, 0, fmt.Errorf("create widget %q on %q: %w", w.Title, spec.input.Name, err)
			}
			widgetCount++
		}
	}
	return len(specs), widgetCount, nil
}
