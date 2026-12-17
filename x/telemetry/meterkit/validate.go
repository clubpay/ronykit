package meterkit

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/clubpay/ronykit/x/rkit"
)

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*[a-z0-9]$`)

// Rules are the checks that Validate runs on a Set. Start from DefaultRules.
type Rules struct {
	// Prefix that every name must have, for example "app_". Names in
	// StandardNames are exempt.
	Prefix string
	// StandardNames are names from a public convention, such as
	// "http_server_request_duration". They need no prefix.
	StandardNames []string
	// ForbiddenLabels are label keys that must not exist, because their
	// values have no bound or identify a person or a tenant.
	ForbiddenLabels []string
	// MaxLabelValues is the largest Max of a label with no closed list.
	MaxLabelValues int
	// SeriesBudget is the largest MaxSeries of a metric with no
	// SeriesBudgetNote.
	SeriesBudget int
}

// DefaultRules returns the recommended rules for names with the given prefix.
func DefaultRules(prefix string) Rules {
	return Rules{
		Prefix: prefix,
		StandardNames: []string{
			"http_server_request_duration", "http_server_active_requests",
			"http_client_request_duration",
		},
		ForbiddenLabels: []string{
			"user_id", "account_id", "person_id", "email", "ip", "client_ip",
			"team_id", "tenant_id", "org_id",
			"task_id", "session_id", "request_id", "trace_id", "span_id",
			"deployment_id", "environment_id", "id",
			"path", "url", "uri", "query", "error", "message",
		},
		MaxLabelValues: 20,
		SeriesBudget:   500,
	}
}

// Problem is one broken rule.
type Problem struct {
	// Metric is the name of the definition.
	Metric string
	// Rule is a short stable identifier, for example "unit".
	Rule string
	// Message says what is wrong and how to fix it.
	Message string
}

func (p Problem) String() string { return p.Metric + ": " + p.Rule + ": " + p.Message }

// Validate checks every definition of the Set against the rules. An empty
// result means the Set is valid. Run it in a test, so that a bad definition
// cannot be merged.
func (s *Set) Validate(r Rules) []Problem {
	var out []Problem

	seen := map[string]string{}

	for _, d := range s.Defs() {
		add := func(rule, format string, args ...any) {
			out = append(out, Problem{Metric: d.Name, Rule: rule, Message: fmt.Sprintf(format, args...)})
		}

		out = append(out, checkName(d, r)...)

		if other, dup := seen[d.PromName()]; dup {
			add("duplicate", "has the same exported name %q as %q", d.PromName(), other)
		}

		seen[d.PromName()] = d.Name

		if strings.TrimSpace(d.Desc) == "" {
			add("desc", "needs a description")
		}

		if strings.TrimSpace(d.Owner) == "" {
			add("owner", "needs an owner")
		}

		if d.Audience == 0 {
			add("audience", "needs an audience: Operations, Business, or both")
		}

		if !validUnit(d.Unit) {
			add("unit", "unit %q is not allowed; use Seconds, Bytes, Ratio, or Count(thing)", string(d.Unit))
		}

		out = append(out, checkHistogram(d)...)
		out = append(out, checkLabels(d, r)...)

		if r.SeriesBudget > 0 && d.SeriesBudgetNote == "" && d.MaxSeries() > r.SeriesBudget {
			add("series", "can have %d series, above the budget of %d; remove a label, "+
				"shorten a value list, or explain it in SeriesBudgetNote", d.MaxSeries(), r.SeriesBudget)
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Metric < out[j].Metric })

	return out
}

func checkName(d Def, r Rules) []Problem {
	var out []Problem

	add := func(format string, args ...any) {
		out = append(out, Problem{Metric: d.Name, Rule: "name", Message: fmt.Sprintf(format, args...)})
	}

	if !nameRE.MatchString(d.Name) {
		add("must be snake_case: lowercase letters, digits, and underscores")

		return out
	}

	if !rkit.Contains(r.StandardNames, d.Name) && !strings.HasPrefix(d.Name, r.Prefix) {
		add("must start with %q", r.Prefix)
	}

	for _, suffix := range []string{
		"_total", "_seconds", "_bytes", "_ratio", "_milliseconds", "_ms", "_count", "_sum", "_bucket",
	} {
		if strings.HasSuffix(d.Name, suffix) {
			add(
				"must not end with %q; the exporter adds the unit and _total, and other suffixes are reserved",
				suffix,
			)
		}
	}

	return out
}

func validUnit(u Unit) bool {
	return u == Seconds || u == Bytes || u == Ratio || u.IsCount()
}

func checkHistogram(d Def) []Problem {
	if d.Kind != KindHistogram {
		return nil
	}

	bad := func(msg string) []Problem {
		return []Problem{{Metric: d.Name, Rule: "buckets", Message: msg}}
	}

	if len(d.Buckets) == 0 {
		return bad("a histogram needs Buckets; use a profile such as BucketsRPC")
	}

	if !sort.Float64sAreSorted(d.Buckets) {
		return bad("Buckets must be in ascending order")
	}

	return nil
}

func checkLabels(d Def, r Rules) []Problem {
	var out []Problem

	add := func(format string, args ...any) {
		out = append(out, Problem{Metric: d.Name, Rule: "label", Message: fmt.Sprintf(format, args...)})
	}

	if len(d.Labels) > MaxLabels {
		add("has %d labels; the limit is %d", len(d.Labels), MaxLabels)
	}

	keys := map[string]bool{}

	for _, l := range d.Labels {
		switch {
		case !nameRE.MatchString(l.Key):
			add("label key %q must be snake_case", l.Key)
		case keys[l.Key]:
			add("label key %q is used twice", l.Key)
		case rkit.Contains(r.ForbiddenLabels, l.Key):
			add("label key %q is forbidden: its values have no bound or identify a person or a tenant", l.Key)
		}

		keys[l.Key] = true

		switch {
		case len(l.Values) > 0 && l.Max > 0:
			add("label %q has both Values and Max; use one", l.Key)
		case len(l.Values) == 0 && l.Max <= 0:
			add("label %q needs a closed list in Values, or a bound in Max", l.Key)
		case l.Max > r.MaxLabelValues && r.MaxLabelValues > 0 && d.SeriesBudgetNote == "":
			add("label %q has Max %d, above the limit of %d", l.Key, l.Max, r.MaxLabelValues)
		}

		for _, v := range l.Values {
			if strings.TrimSpace(v) == "" {
				add("label %q has an empty value", l.Key)
			}
		}
	}

	return out
}

// Entry is one metric in an exported catalog.
type Entry struct {
	// Name is the exported (Prometheus) name.
	Name string `json:"name"`
	// Instrument is the name in the definition, as the code records it.
	Instrument string       `json:"instrument"`
	Kind       string       `json:"kind"`
	Unit       string       `json:"unit"`
	Desc       string       `json:"description"`
	Labels     []EntryLabel `json:"labels,omitempty"`
	Buckets    []float64    `json:"buckets,omitempty"`
	Owner      string       `json:"owner"`
	Audience   []string     `json:"audience"`
	Stability  string       `json:"stability"`
	MaxSeries  int          `json:"maxSeries"`
}

// EntryLabel is one label of an Entry.
type EntryLabel struct {
	Key    string   `json:"key"`
	Values []string `json:"values,omitempty"`
	Max    int      `json:"max,omitempty"`
	Doc    string   `json:"doc,omitempty"`
}

// Export returns the catalog of the Set, sorted by exported name. Marshal it
// to JSON for a reference page, a dashboard generator, or a CI check.
func (s *Set) Export() []Entry {
	defs := s.Defs()
	out := make([]Entry, 0, len(defs))

	for _, d := range defs {
		e := Entry{
			Name:       d.PromName(),
			Instrument: d.Name,
			Kind:       d.Kind.String(),
			Unit:       string(d.Unit),
			Desc:       d.Desc,
			Buckets:    d.Buckets,
			Owner:      d.Owner,
			Audience:   d.Audience.names(),
			Stability:  d.Stability.String(),
			MaxSeries:  d.MaxSeries(),
		}

		for _, l := range d.Labels {
			e.Labels = append(e.Labels, EntryLabel{Key: l.Key, Values: l.Values, Max: l.Max, Doc: l.Doc})
		}

		out = append(out, e)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}
