package meterkit

import (
	"context"
	"errors"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

type Exporter struct {
	name       string
	mp         *sdkmetric.MeterProvider
	rd         sdkmetric.Reader
	readers    []sdkmetric.Reader
	views      []sdkmetric.View
	attrs      []attribute.KeyValue
	runtime    bool
	server     *http.Server
	shutdownFn func(ctx context.Context) error
}

func NewExporter(opt ...ExporterOption) (*Exporter, error) {
	exp := &Exporter{
		name: "meterKIT",
	}

	for _, o := range opt {
		err := o(exp)
		if err != nil {
			exp.closeServer()

			return nil, err
		}
	}

	opts := make([]sdkmetric.Option, 0, len(exp.readers)+3)
	if exp.rd != nil {
		opts = append(opts, sdkmetric.WithReader(exp.rd))
	}

	for _, rd := range exp.readers {
		opts = append(opts, sdkmetric.WithReader(rd))
	}

	if len(exp.views) > 0 {
		opts = append(opts, sdkmetric.WithView(exp.views...))
	}

	// The resource is set only when a caller asked for one, so an exporter
	// built with the older options reports what it always did.
	if len(exp.attrs) > 0 {
		res, err := resource.Merge(
			resource.Default(),
			resource.NewSchemaless(
				append([]attribute.KeyValue{semconv.ServiceName(exp.name)}, exp.attrs...)...),
		)
		if err != nil {
			exp.closeServer()

			return nil, err
		}

		opts = append(opts, sdkmetric.WithResource(res))
	}

	exp.mp = sdkmetric.NewMeterProvider(opts...)

	if exp.runtime {
		if err := runtime.Start(runtime.WithMeterProvider(exp.mp)); err != nil {
			_ = exp.Shutdown(context.Background())

			return nil, err
		}
	}

	return exp, nil
}

func (exp *Exporter) Meter(name string) metric.Meter {
	return exp.mp.Meter(name)
}

func (exp *Exporter) MeterProvider() metric.MeterProvider {
	return exp.mp
}

// Shutdown stops the metrics HTTP server that WithPrometheusServer started,
// then flushes and stops the provider with all its readers.
func (exp *Exporter) Shutdown(ctx context.Context) error {
	var errs []error

	if exp.server != nil {
		errs = append(errs, exp.server.Shutdown(ctx))
	}

	// Without extra readers this is the older behaviour: the one reader's own
	// shutdown. With them, the provider shuts every reader down.
	if exp.shutdownFn != nil && len(exp.readers) == 0 {
		errs = append(errs, exp.shutdownFn(ctx))
	} else {
		errs = append(errs, exp.mp.Shutdown(ctx))
	}

	return errors.Join(errs...)
}

func (exp *Exporter) closeServer() {
	if exp.server != nil {
		_ = exp.server.Close()
	}
}

func (exp *Exporter) SetAsGlobal() {
	otel.SetMeterProvider(exp.mp)
}
