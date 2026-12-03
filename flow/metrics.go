package flow

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/contrib/opentelemetry"
)

// NewOTelMetricsHandler returns a MetricsHandler that records the Temporal
// client and worker metrics on an OpenTelemetry meter. A nil meter uses the
// global meter provider, so the handler works with the provider that
// meterkit's SetAsGlobal installs.
//
//	flow.NewBackend(flow.BackendConfig{
//		// ...
//		MetricsHandler: flow.NewOTelMetricsHandler(nil),
//	})
//
// The metric names are the SDK's own, for example
// temporal_workflow_task_schedule_to_start_latency.
func NewOTelMetricsHandler(meter metric.Meter) MetricsHandler {
	if meter == nil {
		meter = otel.Meter("github.com/clubpay/ronykit/flow")
	}

	return opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{Meter: meter})
}
