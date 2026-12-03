package flow_test

import (
	"context"
	"testing"

	"github.com/clubpay/ronykit/flow"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestOTelMetricsHandlerRecordsOnTheMeter(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	h := flow.NewOTelMetricsHandler(mp.Meter("test"))
	h.WithTags(map[string]string{"task_queue": "q"}).Counter("temporal_request").Inc(3)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}

	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "temporal_request" {
				continue
			}

			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 3 {
				t.Fatalf("unexpected data: %#v", m.Data)
			}

			return
		}
	}

	t.Fatal("temporal_request was not recorded")
}

func TestOTelMetricsHandlerNilMeterUsesGlobal(t *testing.T) {
	if flow.NewOTelMetricsHandler(nil) == nil {
		t.Fatal("nil handler")
	}
}
