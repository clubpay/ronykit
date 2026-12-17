// Package metertest reads the metrics that a meterkit.Set records in a test.
//
//	rec := metertest.New(t, metrics.Catalog)
//	doTheWork()
//	require.Equal(t, int64(1), rec.Count(metrics.TaskCompleted.Def(), "ok"))
package metertest

import (
	"context"
	"testing"

	"github.com/clubpay/ronykit/x/telemetry/meterkit"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Recorder collects what the bound Sets record.
type Recorder struct {
	tb     testing.TB
	reader *sdkmetric.ManualReader
}

// New binds the Sets to a provider that lives for the test and returns a
// Recorder for it. After the test the Sets go back to the global provider.
// Tests that share a Set must not run in parallel.
func New(tb testing.TB, sets ...*meterkit.Set) *Recorder {
	tb.Helper()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	for _, s := range sets {
		s.Bind(mp)
	}

	tb.Cleanup(func() {
		for _, s := range sets {
			s.Bind(otel.GetMeterProvider())
		}

		_ = mp.Shutdown(context.Background())
	})

	return &Recorder{tb: tb, reader: reader}
}

// Count returns the value of a counter or an up-down counter for the label
// values, in the order of the definition. It is 0 when nothing was recorded.
func (r *Recorder) Count(def meterkit.Def, values ...string) int64 {
	r.tb.Helper()

	want := labelSet(def, values)

	sum, ok := r.find(def).(metricdata.Sum[int64])
	if !ok {
		return 0
	}

	for _, dp := range sum.DataPoints {
		if dp.Attributes.Equals(&want) {
			return dp.Value
		}
	}

	return 0
}

// Value returns the last value of a gauge or an observable gauge and whether
// one was recorded.
func (r *Recorder) Value(def meterkit.Def, values ...string) (float64, bool) {
	r.tb.Helper()

	want := labelSet(def, values)

	gauge, ok := r.find(def).(metricdata.Gauge[float64])
	if !ok {
		return 0, false
	}

	for _, dp := range gauge.DataPoints {
		if dp.Attributes.Equals(&want) {
			return dp.Value, true
		}
	}

	return 0, false
}

// Observations is what a histogram recorded for one label combination.
type Observations struct {
	Count uint64
	Sum   float64
	// Bounds are the bucket upper bounds, and BucketCounts has one more
	// element than Bounds: the last is the +Inf bucket.
	Bounds       []float64
	BucketCounts []uint64
}

// Histogram returns what a histogram recorded for the label values.
func (r *Recorder) Histogram(def meterkit.Def, values ...string) Observations {
	r.tb.Helper()

	want := labelSet(def, values)

	hist, ok := r.find(def).(metricdata.Histogram[float64])
	if !ok {
		return Observations{}
	}

	for _, dp := range hist.DataPoints {
		if dp.Attributes.Equals(&want) {
			return Observations{
				Count:        dp.Count,
				Sum:          dp.Sum,
				Bounds:       dp.Bounds,
				BucketCounts: dp.BucketCounts,
			}
		}
	}

	return Observations{}
}

// Series returns how many label combinations a metric has recorded.
func (r *Recorder) Series(def meterkit.Def) int {
	r.tb.Helper()

	switch data := r.find(def).(type) {
	case metricdata.Sum[int64]:
		return len(data.DataPoints)
	case metricdata.Gauge[float64]:
		return len(data.DataPoints)
	case metricdata.Histogram[float64]:
		return len(data.DataPoints)
	default:
		return 0
	}
}

func (r *Recorder) find(def meterkit.Def) metricdata.Aggregation {
	r.tb.Helper()

	var rm metricdata.ResourceMetrics
	if err := r.reader.Collect(context.Background(), &rm); err != nil {
		r.tb.Fatalf("metertest: collect: %v", err)
	}

	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == def.Name {
				return m.Data
			}
		}
	}

	return nil
}

func labelSet(def meterkit.Def, values []string) attribute.Set {
	kvs := make([]attribute.KeyValue, 0, len(def.Labels))

	for i, l := range def.Labels {
		v := meterkit.Other
		if i < len(values) {
			v = values[i]
		}

		kvs = append(kvs, attribute.String(l.Key, v))
	}

	return attribute.NewSet(kvs...)
}
