package meterkit

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/clubpay/ronykit/x/rkit"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Set is a catalog of metric definitions and their instruments. Declare one
// Set for a code base and define every metric through it:
//
//	var Catalog = meterkit.NewSet("app")
//
//	var TaskCompleted = Catalog.Counter(meterkit.Def{
//		Name:     "app_task_completed",
//		Unit:     meterkit.Count("task"),
//		Desc:     "Tasks that reached a final state.",
//		Labels:   []meterkit.Label{meterkit.OutcomeLabel},
//		Owner:    "task",
//		Audience: meterkit.Operations,
//	})
//
//	TaskCompleted.Add(ctx, 1, meterkit.OutcomeOK)
//
// The instruments use the global meter provider, so they work when they are
// package variables: the provider that SetAsGlobal installs later takes over.
// A test binds the Set to its own provider with Bind or metertest.
type Set struct {
	scope string

	mu    sync.Mutex
	defs  []Def
	binds []func(metric.Meter)
	meter metric.Meter
}

// NewSet returns an empty Set. scope is the OpenTelemetry instrumentation
// scope name of its instruments.
func NewSet(scope string) *Set {
	return &Set{scope: scope, meter: otel.Meter(scope)}
}

// Defs returns the definitions in the order they were added.
func (s *Set) Defs() []Def {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]Def(nil), s.defs...)
}

// Bind moves every instrument of the Set to the given provider. Use it in a
// test, or when a process does not use the global provider.
func (s *Set) Bind(mp metric.MeterProvider) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.meter = mp.Meter(s.scope)
	for _, bind := range s.binds {
		bind(s.meter)
	}
}

func (s *Set) add(d Def, bind func(metric.Meter)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.defs = append(s.defs, d)
	s.binds = append(s.binds, bind)
	bind(s.meter)
}

// labelKey is the cache key of one combination of label values.
type labelKey [MaxLabels]string

// labels turns label values into a cached attribute set. A value that the
// definition does not allow becomes Other.
type labels struct {
	defs []Label

	mu    sync.RWMutex
	cache map[labelKey]*labelOpts
	seen  []map[string]struct{}
}

// labelOpts holds the measurement options of one label combination. They are
// built once: passing a cached slice to an instrument allocates nothing.
type labelOpts struct {
	add     []metric.AddOption
	record  []metric.RecordOption
	observe []metric.ObserveOption
}

func newLabelOpts(set attribute.Set) *labelOpts {
	opt := metric.WithAttributeSet(set)

	return &labelOpts{
		add:     []metric.AddOption{opt},
		record:  []metric.RecordOption{opt},
		observe: []metric.ObserveOption{opt},
	}
}

func newLabels(defs []Label) *labels {
	if len(defs) > MaxLabels {
		defs = defs[:MaxLabels]
	}

	return &labels{
		defs:  defs,
		cache: map[labelKey]*labelOpts{},
		seen:  make([]map[string]struct{}, len(defs)),
	}
}

// opts returns the options for values, in the order of the definition's
// labels. Missing values are recorded as Other and extra values are dropped.
func (l *labels) opts(values []string) *labelOpts {
	var key labelKey

	for i := range l.defs {
		if i < len(values) {
			key[i] = values[i]
		} else {
			key[i] = Other
		}
	}

	l.mu.RLock()
	opts, ok := l.cache[key]
	l.mu.RUnlock()

	if ok {
		return opts
	}

	return l.build(key)
}

func (l *labels) build(key labelKey) *labelOpts {
	l.mu.Lock()
	defer l.mu.Unlock()

	if opts, ok := l.cache[key]; ok {
		return opts
	}

	kvs := make([]attribute.KeyValue, 0, len(l.defs))
	for i, def := range l.defs {
		kvs = append(kvs, attribute.String(def.Key, l.allowed(i, key[i])))
	}

	opts := newLabelOpts(attribute.NewSet(kvs...))
	// The cache key is the raw input. Its size is bounded only for values
	// from closed lists, so stop caching when callers pass free text.
	if len(l.cache) < maxCachedLabelSets {
		l.cache[key] = opts
	}

	return opts
}

// maxCachedLabelSets bounds the cache when a caller passes unbounded values
// (each still maps to an allowed value or Other).
const maxCachedLabelSets = 4096

func (l *labels) allowed(i int, value string) string {
	def := l.defs[i]
	if len(def.Values) > 0 {
		if rkit.Contains(def.Values, value) {
			return value
		}

		return Other
	}

	if value == "" {
		return Other
	}

	if l.seen[i] == nil {
		l.seen[i] = map[string]struct{}{}
	}

	if _, ok := l.seen[i][value]; ok {
		return value
	}

	if len(l.seen[i]) >= def.Max {
		return Other
	}

	l.seen[i][value] = struct{}{}

	return value
}

// Counter is a metric that only goes up.
type Counter struct {
	def    Def
	labels *labels
	inst   atomic.Pointer[metric.Int64Counter]
}

// Counter adds a counter definition to the Set.
func (s *Set) Counter(d Def) *Counter {
	d.Kind = KindCounter
	c := &Counter{def: d, labels: newLabels(d.Labels)}

	s.add(d, func(m metric.Meter) {
		inst, err := m.Int64Counter(d.Name, metric.WithDescription(d.Desc), metric.WithUnit(string(d.Unit)))
		if err == nil {
			c.inst.Store(&inst)
		}
	})

	return c
}

// Def returns the definition.
func (c *Counter) Def() Def { return c.def }

// Add adds n. values are the label values in the order of the definition.
func (c *Counter) Add(ctx context.Context, n int64, values ...string) {
	if inst := c.inst.Load(); inst != nil {
		(*inst).Add(ctx, n, c.labels.opts(values).add...)
	}
}

// UpDownCounter is a metric that goes up and down by deltas.
type UpDownCounter struct {
	def    Def
	labels *labels
	inst   atomic.Pointer[metric.Int64UpDownCounter]
}

// UpDownCounter adds an up-down counter definition to the Set.
func (s *Set) UpDownCounter(d Def) *UpDownCounter {
	d.Kind = KindUpDownCounter
	c := &UpDownCounter{def: d, labels: newLabels(d.Labels)}

	s.add(d, func(m metric.Meter) {
		inst, err := m.Int64UpDownCounter(
			d.Name,
			metric.WithDescription(d.Desc),
			metric.WithUnit(string(d.Unit)),
		)
		if err == nil {
			c.inst.Store(&inst)
		}
	})

	return c
}

// Def returns the definition.
func (c *UpDownCounter) Def() Def { return c.def }

// Add adds n, which can be negative.
func (c *UpDownCounter) Add(ctx context.Context, n int64, values ...string) {
	if inst := c.inst.Load(); inst != nil {
		(*inst).Add(ctx, n, c.labels.opts(values).add...)
	}
}

// Gauge is a metric that records the current value.
type Gauge struct {
	def    Def
	labels *labels
	inst   atomic.Pointer[metric.Float64Gauge]
}

// Gauge adds a gauge definition to the Set.
func (s *Set) Gauge(d Def) *Gauge {
	d.Kind = KindGauge
	g := &Gauge{def: d, labels: newLabels(d.Labels)}

	s.add(d, func(m metric.Meter) {
		inst, err := m.Float64Gauge(d.Name, metric.WithDescription(d.Desc), metric.WithUnit(string(d.Unit)))
		if err == nil {
			g.inst.Store(&inst)
		}
	})

	return g
}

// Def returns the definition.
func (g *Gauge) Def() Def { return g.def }

// Record sets the current value.
func (g *Gauge) Record(ctx context.Context, v float64, values ...string) {
	if inst := g.inst.Load(); inst != nil {
		(*inst).Record(ctx, v, g.labels.opts(values).record...)
	}
}

// Histogram is a metric that records a distribution.
type Histogram struct {
	def    Def
	labels *labels
	inst   atomic.Pointer[metric.Float64Histogram]
}

// Histogram adds a histogram definition to the Set. The buckets of the
// definition are passed to the SDK as instrument advice.
func (s *Set) Histogram(d Def) *Histogram {
	d.Kind = KindHistogram
	h := &Histogram{def: d, labels: newLabels(d.Labels)}

	s.add(d, func(m metric.Meter) {
		opts := []metric.Float64HistogramOption{
			metric.WithDescription(d.Desc), metric.WithUnit(string(d.Unit)),
		}
		if len(d.Buckets) > 0 {
			opts = append(opts, metric.WithExplicitBucketBoundaries(d.Buckets...))
		}

		inst, err := m.Float64Histogram(d.Name, opts...)
		if err == nil {
			h.inst.Store(&inst)
		}
	})

	return h
}

// Def returns the definition.
func (h *Histogram) Def() Def { return h.def }

// Record records one value in the unit of the definition.
func (h *Histogram) Record(ctx context.Context, v float64, values ...string) {
	if inst := h.inst.Load(); inst != nil {
		(*inst).Record(ctx, v, h.labels.opts(values).record...)
	}
}

// Observer records the values of an observable gauge during one collection.
type Observer func(v float64, values ...string)

// ObservableGauge is a gauge that a callback reads at each collection.
type ObservableGauge struct {
	def Def
}

// Def returns the definition.
func (g *ObservableGauge) Def() Def { return g.def }

// ObservableGauge adds a gauge that calls fn at each collection. fn must be
// fast and must not block: read a value that another goroutine keeps current.
func (s *Set) ObservableGauge(d Def, fn func(ctx context.Context, observe Observer)) *ObservableGauge {
	d.Kind = KindObservableGauge
	lbl := newLabels(d.Labels)

	var reg atomic.Pointer[metric.Registration]

	s.add(d, func(m metric.Meter) {
		if old := reg.Swap(nil); old != nil {
			_ = (*old).Unregister()
		}

		inst, err := m.Float64ObservableGauge(
			d.Name,
			metric.WithDescription(d.Desc),
			metric.WithUnit(string(d.Unit)),
		)
		if err != nil {
			return
		}

		r, err := m.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
			fn(ctx, func(v float64, values ...string) {
				o.ObserveFloat64(inst, v, lbl.opts(values).observe...)
			})

			return nil
		}, inst)
		if err == nil {
			reg.Store(&r)
		}
	})

	return &ObservableGauge{def: d}
}
