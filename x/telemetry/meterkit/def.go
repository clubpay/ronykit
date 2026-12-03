package meterkit

import (
	"strings"

	"github.com/clubpay/ronykit/x/rkit"
)

// Kind is the instrument kind of a metric definition.
type Kind uint8

const (
	// KindCounter only goes up. The Prometheus name gets the suffix _total.
	KindCounter Kind = iota + 1
	// KindUpDownCounter goes up and down by deltas, for example requests in
	// progress.
	KindUpDownCounter
	// KindGauge records the current value.
	KindGauge
	// KindHistogram records a distribution in explicit buckets.
	KindHistogram
	// KindObservableGauge is read by a callback at each collection.
	KindObservableGauge
)

func (k Kind) String() string {
	switch k {
	case KindCounter:
		return "counter"
	case KindUpDownCounter:
		return "updowncounter"
	case KindGauge:
		return "gauge"
	case KindHistogram:
		return "histogram"
	case KindObservableGauge:
		return "observable_gauge"
	default:
		return "unknown"
	}
}

// Unit is a UCUM unit. Use base units only: seconds, not milliseconds.
type Unit string

const (
	// Seconds adds the suffix _seconds to the Prometheus name.
	Seconds Unit = "s"
	// Bytes adds the suffix _bytes to the Prometheus name.
	Bytes Unit = "By"
	// Ratio is a value from 0 to 1. It adds the suffix _ratio.
	Ratio Unit = "1"
)

// Count is the unit of a count of things, for example Count("request"). It
// adds no suffix to the Prometheus name.
func Count(thing string) Unit { return Unit("{" + thing + "}") }

// IsCount reports whether u was made by Count.
func (u Unit) IsCount() bool {
	return len(u) > 2 && strings.HasPrefix(string(u), "{") && strings.HasSuffix(string(u), "}")
}

func (u Unit) suffix() string {
	switch u {
	case Seconds:
		return "_seconds"
	case Bytes:
		return "_bytes"
	case Ratio:
		return "_ratio"
	default:
		return ""
	}
}

// Audience says who reads a metric. A metric can have both.
type Audience uint8

const (
	// Operations metrics show the health of the system.
	Operations Audience = 1 << iota
	// Business metrics show what users do with the product.
	Business
)

func (a Audience) names() []string {
	var out []string
	if a&Operations != 0 {
		out = append(out, "operations")
	}

	if a&Business != 0 {
		out = append(out, "business")
	}

	return out
}

// Stability says how safe it is to build on a metric.
type Stability uint8

const (
	// Experimental metrics can change. It is the default.
	Experimental Stability = iota
	// Stable metrics change only with a deprecation period.
	Stable
	// Deprecated metrics will be removed.
	Deprecated
)

func (s Stability) String() string {
	switch s {
	case Stable:
		return "stable"
	case Deprecated:
		return "deprecated"
	default:
		return "experimental"
	}
}

// Other is the value recorded for a label value that the definition does not
// allow. It keeps the number of series bounded.
const Other = "other"

// MaxLabels is the largest number of labels of one definition.
const MaxLabels = 6

// Label is one label (OpenTelemetry attribute) of a metric.
type Label struct {
	// Key is the label name in snake_case.
	Key string
	// Values is the closed list of allowed values. A value outside the list
	// is recorded as Other.
	Values []string
	// Max bounds a label with no closed list: the first Max different values
	// are kept and later ones are recorded as Other. Use it only for a set
	// that the code does not know, such as registered route patterns.
	Max int
	// Doc says what the label means.
	Doc string
}

// size is the largest number of different values the label can have.
func (l Label) size() int {
	if len(l.Values) > 0 {
		n := len(l.Values)
		if !rkit.Contains(l.Values, Other) {
			n++
		}

		return n
	}

	return l.Max + 1
}

// Buckets are the upper bounds of a histogram, in the unit of the metric.
type Buckets []float64

// Bucket profiles for durations in seconds. BucketsRPC is the set that the
// OpenTelemetry HTTP conventions advise.
var (
	// BucketsRPC is for requests and database calls: 5 ms to 10 s.
	BucketsRPC = Buckets{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	// BucketsExternal is for calls to other systems: 50 ms to 60 s.
	BucketsExternal = Buckets{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	// BucketsLLM is for model calls and agent turns: 0.5 s to 10 min.
	BucketsLLM = Buckets{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600}
	// BucketsJob is for background jobs: 1 s to 1 h.
	BucketsJob = Buckets{1, 5, 15, 60, 300, 900, 1800, 3600}
	// BucketsLifecycle is for long state changes: 5 s to 2 h.
	BucketsLifecycle = Buckets{5, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200}
)

// Outcome values shared by every metric with an outcome label, so that
// dashboards can use one colour and one query form for all of them.
const (
	OutcomeOK        = "ok"
	OutcomeError     = "error"
	OutcomeDenied    = "denied"
	OutcomeInvalid   = "invalid"
	OutcomeTimeout   = "timeout"
	OutcomeCancelled = "cancelled"
)

// OutcomeLabel is the standard outcome label.
var OutcomeLabel = Label{
	Key: "outcome",
	Values: []string{
		OutcomeOK, OutcomeError, OutcomeDenied, OutcomeInvalid, OutcomeTimeout, OutcomeCancelled,
	},
	Doc: "Result of the operation.",
}

// Def is the definition of one metric. A Set turns it into an instrument.
type Def struct {
	// Name is the metric name in snake_case without the unit and without
	// _total: the Prometheus exporter adds both. Example: "app_task_completed".
	Name string
	Kind Kind
	Unit Unit
	// Desc is one sentence that says what the metric counts or measures.
	Desc   string
	Labels []Label
	// Buckets is required for a histogram. Use a profile such as BucketsRPC.
	Buckets Buckets
	// Owner is the team or module that maintains the metric.
	Owner     string
	Audience  Audience
	Stability Stability
	// SeriesBudgetNote explains why a metric may exceed the series budget of
	// the validation rules. Empty means the budget applies.
	SeriesBudgetNote string
}

// PromName is the name the Prometheus exporter gives the metric. A histogram
// also has the series <name>_bucket, <name>_sum and <name>_count.
func (d Def) PromName() string {
	name := d.Name
	if s := d.Unit.suffix(); s != "" && !strings.HasSuffix(name, s) {
		name += s
	}

	if d.Kind == KindCounter && !strings.HasSuffix(name, "_total") {
		name += "_total"
	}

	return name
}

// MaxSeries is the largest number of series the metric can have in one
// process: the product of the label sizes, times the bucket series for a
// histogram.
func (d Def) MaxSeries() int {
	n := 1
	for _, l := range d.Labels {
		n *= l.size()
	}

	if d.Kind == KindHistogram {
		// One series for each bucket, +Inf, _sum and _count.
		n *= len(d.Buckets) + 3
	}

	return n
}
