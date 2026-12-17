package meterkit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	prom "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

type ExporterOption func(e *Exporter) error

// WithName sets the service name. With WithResource it becomes the
// service.name resource attribute.
func WithName(name string) ExporterOption {
	return func(e *Exporter) error {
		e.name = name

		return nil
	}
}

// WithPrometheus serves the default Prometheus registry on the port in a
// background goroutine. A port that cannot open is not reported. New code
// should use WithPrometheusServer.
func WithPrometheus(path string, port int, opt ...prometheus.Option) ExporterOption {
	return func(e *Exporter) error {
		exp, err := NewPrometheusExporter(opt...)
		if err != nil {
			return err
		}

		e.rd = exp
		e.shutdownFn = exp.Shutdown

		go RunPrometheusServer(path, port)

		return nil
	}
}

// WithPrometheusServer serves the metrics as Prometheus text at path on addr
// (for example ":2374"). Unlike WithPrometheus:
//
//   - NewExporter returns an error when addr cannot be opened;
//   - Shutdown stops the server;
//   - the exporter has its own registry with the Go and process collectors,
//     so two exporters in one process do not collide.
func WithPrometheusServer(addr, path string, opt ...prometheus.Option) ExporterOption {
	return func(e *Exporter) error {
		if e.server != nil {
			return errors.New("meterkit: WithPrometheusServer is set twice")
		}

		reg := prom.NewRegistry()
		reg.MustRegister(
			collectors.NewGoCollector(),
			collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		)

		exp, err := prometheus.New(append([]prometheus.Option{prometheus.WithRegisterer(reg)}, opt...)...)
		if err != nil {
			return err
		}

		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
		if err != nil {
			return fmt.Errorf("meterkit: metrics listener %s: %w", addr, err)
		}

		mux := http.NewServeMux()
		mux.Handle(path, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))

		e.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		e.readers = append(e.readers, exp)

		go func() { _ = e.server.Serve(ln) }()

		return nil
	}
}

// WithMetricReader sets the main reader. A second call replaces the first;
// use WithExtraReader to add one.
func WithMetricReader(rd sdkmetric.Reader) ExporterOption {
	return func(e *Exporter) error {
		e.rd = rd

		return nil
	}
}

// WithExtraReader adds a reader beside the main one, for example a periodic
// OTLP reader beside the Prometheus endpoint.
func WithExtraReader(rd sdkmetric.Reader) ExporterOption {
	return func(e *Exporter) error {
		e.readers = append(e.readers, rd)

		return nil
	}
}

// WithResource adds resource attributes, such as the service version, and
// turns the name of WithName into the service.name attribute. Without it the
// SDK reports the service as unknown_service.
func WithResource(attrs ...attribute.KeyValue) ExporterOption {
	return func(e *Exporter) error {
		if e.attrs == nil {
			e.attrs = []attribute.KeyValue{}
		}

		e.attrs = append(e.attrs, attrs...)

		return nil
	}
}

// WithView adds SDK views, for example to drop an attribute or to change the
// buckets of an instrument that the code does not own.
func WithView(views ...sdkmetric.View) ExporterOption {
	return func(e *Exporter) error {
		e.views = append(e.views, views...)

		return nil
	}
}

// WithRuntimeMetrics records the Go runtime metrics of the OpenTelemetry
// conventions (go.memory.used, go.goroutine.count and others).
func WithRuntimeMetrics() ExporterOption {
	return func(e *Exporter) error {
		e.runtime = true

		return nil
	}
}

func NewPrometheusExporter(opt ...prometheus.Option) (*prometheus.Exporter, error) {
	return prometheus.New(opt...)
}

func RunPrometheusServer(path string, port int) {
	mux := http.NewServeMux()
	mux.Handle(path, promhttp.HandlerFor(prom.DefaultGatherer, promhttp.HandlerOpts{}))
	_ = http.ListenAndServe(fmt.Sprintf(":%d", port), mux) // nosemgrep
}
