package meterkit_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/clubpay/ronykit/x/telemetry/meterkit"
	"github.com/clubpay/ronykit/x/telemetry/meterkit/metertest"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

var originLabel = meterkit.Label{Key: "origin", Values: []string{"person", "agent"}}

func newTestSet() (*meterkit.Set, *meterkit.Counter, *meterkit.Histogram) {
	set := meterkit.NewSet("app")
	done := set.Counter(meterkit.Def{
		Name:     "app_task_completed",
		Unit:     meterkit.Count("task"),
		Desc:     "Tasks that reached a final state.",
		Labels:   []meterkit.Label{originLabel, meterkit.OutcomeLabel},
		Owner:    "task",
		Audience: meterkit.Operations | meterkit.Business,
	})
	took := set.Histogram(meterkit.Def{
		Name:     "app_task_duration",
		Unit:     meterkit.Seconds,
		Desc:     "Time from task start to its final state.",
		Labels:   []meterkit.Label{meterkit.OutcomeLabel},
		Buckets:  meterkit.BucketsRPC,
		Owner:    "task",
		Audience: meterkit.Operations,
	})

	return set, done, took
}

func TestCounterRecordsAllowedValuesAndOther(t *testing.T) {
	set, done, _ := newTestSet()
	rec := metertest.New(t, set)
	ctx := context.Background()

	done.Add(ctx, 1, "agent", meterkit.OutcomeOK)
	done.Add(ctx, 2, "agent", meterkit.OutcomeOK)
	// A value outside the closed list, a missing value, and an extra value.
	done.Add(ctx, 1, "robot-7f3a", meterkit.OutcomeOK)
	done.Add(ctx, 1, "person")
	done.Add(ctx, 1, "person", meterkit.OutcomeError, "extra")

	require.Equal(t, int64(3), rec.Count(done.Def(), "agent", meterkit.OutcomeOK))
	require.Equal(t, int64(1), rec.Count(done.Def(), meterkit.Other, meterkit.OutcomeOK))
	require.Equal(t, int64(1), rec.Count(done.Def(), "person", meterkit.Other))
	require.Equal(t, int64(1), rec.Count(done.Def(), "person", meterkit.OutcomeError))
	require.Equal(t, int64(0), rec.Count(done.Def(), "robot-7f3a", meterkit.OutcomeOK))
	require.Equal(t, 4, rec.Series(done.Def()))
}

func TestFreeTextCannotGrowSeries(t *testing.T) {
	set, done, _ := newTestSet()
	rec := metertest.New(t, set)

	for i := range 10_000 {
		done.Add(context.Background(), 1, "user-"+string(rune('a'+i%26))+strings.Repeat("x", i%50), meterkit.OutcomeOK)
	}

	require.Equal(t, 1, rec.Series(done.Def()))
	require.Equal(t, int64(10_000), rec.Count(done.Def(), meterkit.Other, meterkit.OutcomeOK))
}

func TestMaxLabelKeepsFirstValues(t *testing.T) {
	set := meterkit.NewSet("app")
	reqs := set.Counter(meterkit.Def{
		Name: "app_requests", Unit: meterkit.Count("request"), Desc: "Requests by route.",
		Labels: []meterkit.Label{{Key: "route", Max: 2}}, Owner: "api", Audience: meterkit.Operations,
	})
	rec := metertest.New(t, set)
	ctx := context.Background()

	for _, route := range []string{"/a", "/b", "/c", "/d", "/a", ""} {
		reqs.Add(ctx, 1, route)
	}

	require.Equal(t, int64(2), rec.Count(reqs.Def(), "/a"))
	require.Equal(t, int64(1), rec.Count(reqs.Def(), "/b"))
	require.Equal(t, int64(3), rec.Count(reqs.Def(), meterkit.Other))
	require.Equal(t, 3, rec.Series(reqs.Def()))
}

func TestHistogramUsesDefinitionBuckets(t *testing.T) {
	set, _, took := newTestSet()
	rec := metertest.New(t, set)

	took.Record(context.Background(), 0.03, meterkit.OutcomeOK)
	took.Record(context.Background(), 4, meterkit.OutcomeOK)

	got := rec.Histogram(took.Def(), meterkit.OutcomeOK)
	require.Equal(t, uint64(2), got.Count)
	require.InDelta(t, 4.03, got.Sum, 1e-9)
	require.Equal(t, []float64(meterkit.BucketsRPC), got.Bounds)
	// 0.03 s is in the (0.025, 0.05] bucket and 4 s in (2.5, 5]: the default
	// SDK buckets (0, 5, 10, ...) would put both in one bucket.
	require.Equal(t, uint64(1), got.BucketCounts[3])
	require.Equal(t, uint64(1), got.BucketCounts[9])
}

func TestGaugeUpDownAndObservable(t *testing.T) {
	set := meterkit.NewSet("app")
	running := set.UpDownCounter(meterkit.Def{
		Name: "app_turns_running", Unit: meterkit.Count("turn"), Desc: "Turns in progress.",
		Owner: "agent", Audience: meterkit.Operations,
	})
	lag := set.Gauge(meterkit.Def{
		Name: "app_schedule_lag", Unit: meterkit.Seconds, Desc: "Lag of the last schedule tick.",
		Owner: "automation", Audience: meterkit.Operations,
	})

	state := meterkit.Label{Key: "state", Values: []string{"open", "done"}}
	open := set.ObservableGauge(meterkit.Def{
		Name: "app_tasks", Unit: meterkit.Count("task"), Desc: "Tasks by state.",
		Labels: []meterkit.Label{state}, Owner: "task", Audience: meterkit.Operations,
	}, func(_ context.Context, observe meterkit.Observer) {
		observe(7, "open")
		observe(3, "done")
	})

	rec := metertest.New(t, set)
	ctx := context.Background()

	running.Add(ctx, 2)
	running.Add(ctx, -1)
	lag.Record(ctx, 1.5)

	require.Equal(t, int64(1), rec.Count(running.Def()))

	v, ok := rec.Value(lag.Def())
	require.True(t, ok)
	require.InDelta(t, 1.5, v, 1e-9)

	v, ok = rec.Value(open.Def(), "open")
	require.True(t, ok)
	require.InDelta(t, 7, v, 1e-9)

	// Binding again must not leave the callback of the first provider behind.
	rec2 := metertest.New(t, set)
	v, ok = rec2.Value(open.Def(), "done")
	require.True(t, ok)
	require.InDelta(t, 3, v, 1e-9)
}

func TestPromName(t *testing.T) {
	for _, tc := range []struct {
		def  meterkit.Def
		want string
	}{
		{meterkit.Def{Name: "app_task_completed", Kind: meterkit.KindCounter, Unit: meterkit.Count("task")}, "app_task_completed_total"},
		{meterkit.Def{Name: "app_task_duration", Kind: meterkit.KindHistogram, Unit: meterkit.Seconds}, "app_task_duration_seconds"},
		{meterkit.Def{Name: "app_upload", Kind: meterkit.KindCounter, Unit: meterkit.Bytes}, "app_upload_bytes_total"},
		{meterkit.Def{Name: "app_turns_running", Kind: meterkit.KindUpDownCounter, Unit: meterkit.Count("turn")}, "app_turns_running"},
		{meterkit.Def{Name: "app_cache_hit", Kind: meterkit.KindGauge, Unit: meterkit.Ratio}, "app_cache_hit_ratio"},
	} {
		require.Equal(t, tc.want, tc.def.PromName())
	}
}

func TestValidateAcceptsAGoodSet(t *testing.T) {
	set, _, _ := newTestSet()
	require.Empty(t, set.Validate(meterkit.DefaultRules("app_")))
}

func TestValidateReportsEachBrokenRule(t *testing.T) {
	good := meterkit.Def{
		Name: "app_ok", Unit: meterkit.Count("thing"), Desc: "A thing.",
		Owner: "x", Audience: meterkit.Operations,
	}

	change := func(f func(d *meterkit.Def)) meterkit.Def {
		d := good
		f(&d)

		return d
	}

	cases := map[string]struct {
		def       meterkit.Def
		histogram bool
		rule      string
	}{
		"no prefix":       {def: change(func(d *meterkit.Def) { d.Name = "task_done" }), rule: "name"},
		"not snake case":  {def: change(func(d *meterkit.Def) { d.Name = "app_TaskDone" }), rule: "name"},
		"total in name":   {def: change(func(d *meterkit.Def) { d.Name = "app_task_total" }), rule: "name"},
		"unit in name":    {def: change(func(d *meterkit.Def) { d.Name = "app_wait_seconds" }), rule: "name"},
		"milliseconds":    {def: change(func(d *meterkit.Def) { d.Name = "app_wait_ms" }), rule: "name"},
		"no description":  {def: change(func(d *meterkit.Def) { d.Desc = " " }), rule: "desc"},
		"no owner":        {def: change(func(d *meterkit.Def) { d.Owner = "" }), rule: "owner"},
		"no audience":     {def: change(func(d *meterkit.Def) { d.Audience = 0 }), rule: "audience"},
		"bad unit":        {def: change(func(d *meterkit.Def) { d.Unit = "ms" }), rule: "unit"},
		"no unit":         {def: change(func(d *meterkit.Def) { d.Unit = "" }), rule: "unit"},
		"forbidden label": {def: change(func(d *meterkit.Def) { d.Labels = []meterkit.Label{{Key: "team_id", Max: 5}} }), rule: "label"},
		"unbounded label": {def: change(func(d *meterkit.Def) { d.Labels = []meterkit.Label{{Key: "kind"}} }), rule: "label"},
		"max too large":   {def: change(func(d *meterkit.Def) { d.Labels = []meterkit.Label{{Key: "kind", Max: 500}} }), rule: "label"},
		"values and max":  {def: change(func(d *meterkit.Def) { d.Labels = []meterkit.Label{{Key: "kind", Values: []string{"a"}, Max: 3}} }), rule: "label"},
		"duplicate label": {def: change(func(d *meterkit.Def) { d.Labels = []meterkit.Label{meterkit.OutcomeLabel, meterkit.OutcomeLabel} }), rule: "label"},
		"histogram no buckets": {
			def: change(func(d *meterkit.Def) { d.Unit = meterkit.Seconds }), histogram: true, rule: "buckets",
		},
		"histogram unsorted": {
			def:       change(func(d *meterkit.Def) { d.Unit = meterkit.Seconds; d.Buckets = meterkit.Buckets{1, 0.5} }),
			histogram: true, rule: "buckets",
		},
		"series budget": {
			def: change(func(d *meterkit.Def) {
				big := func(key string) meterkit.Label {
					return meterkit.Label{Key: key, Values: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}
				}
				d.Labels = []meterkit.Label{big("one"), big("two"), big("three")}
			}),
			rule: "series",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			set := meterkit.NewSet("app")
			if tc.histogram {
				set.Histogram(tc.def)
			} else {
				set.Counter(tc.def)
			}

			problems := set.Validate(meterkit.DefaultRules("app_"))
			require.NotEmpty(t, problems)

			rules := make([]string, 0, len(problems))
			for _, p := range problems {
				require.Equal(t, tc.def.Name, p.Metric)
				require.NotEmpty(t, p.Message)
				rules = append(rules, p.Rule)
			}

			require.Contains(t, rules, tc.rule, "%v", problems)
		})
	}
}

func TestValidateDuplicateAndStandardNamesAndBudgetNote(t *testing.T) {
	set := meterkit.NewSet("app")
	def := meterkit.Def{
		Name: "app_done", Unit: meterkit.Count("task"), Desc: "Done.", Owner: "x", Audience: meterkit.Operations,
	}
	set.Counter(def)
	set.Counter(def)

	problems := set.Validate(meterkit.DefaultRules("app_"))
	require.Len(t, problems, 1)
	require.Equal(t, "duplicate", problems[0].Rule)

	// A standard name needs no prefix, and a note lifts the series budget.
	std := meterkit.NewSet("app")
	std.Histogram(meterkit.Def{
		Name: "http_server_request_duration", Unit: meterkit.Seconds, Desc: "Request time by route.",
		Labels:  []meterkit.Label{{Key: "http_route", Max: 300}},
		Buckets: meterkit.BucketsRPC, Owner: "runner", Audience: meterkit.Operations,
		SeriesBudgetNote: "Bounded by the number of registered routes.",
	})
	require.Empty(t, std.Validate(meterkit.DefaultRules("app_")))
}

func TestExportIsStableJSON(t *testing.T) {
	set, _, _ := newTestSet()

	body, err := json.Marshal(set.Export())
	require.NoError(t, err)

	var got []map[string]any
	require.NoError(t, json.Unmarshal(body, &got))
	require.Len(t, got, 2)
	require.Equal(t, "app_task_completed_total", got[0]["name"])
	require.Equal(t, "app_task_completed", got[0]["instrument"])
	require.Equal(t, "counter", got[0]["kind"])
	require.Equal(t, []any{"operations", "business"}, got[0]["audience"])
	// 3 origins (2 + other) x 7 outcomes (6 + other).
	require.InDelta(t, 21, got[0]["maxSeries"], 0)
	require.Equal(t, "app_task_duration_seconds", got[1]["name"])
	// 7 outcomes x (11 buckets + Inf + sum + count).
	require.InDelta(t, 98, got[1]["maxSeries"], 0)
}

func TestPrometheusServerOptions(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	set, done, took := newTestSet()

	exp, err := meterkit.NewExporter(
		meterkit.WithName("billing"),
		meterkit.WithResource(attribute.String("service.version", "abc123")),
		meterkit.WithPrometheusServer(addr, "/"),
		meterkit.WithExtraReader(sdkmetric.NewManualReader()),
		meterkit.WithRuntimeMetrics(),
	)
	require.NoError(t, err)

	set.Bind(exp.MeterProvider())
	done.Add(context.Background(), 5, "agent", meterkit.OutcomeOK)
	took.Record(context.Background(), 0.2, meterkit.OutcomeOK)

	// The port is taken now: a second exporter must fail, not start silently.
	_, err = meterkit.NewExporter(meterkit.WithPrometheusServer(addr, "/"))
	require.ErrorContains(t, err, "metrics listener")

	resp, err := http.Get("http://" + addr + "/")
	require.NoError(t, err)

	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	text := string(raw)
	require.Contains(t, text, `app_task_completed_total{`)
	require.Contains(t, text, `origin="agent"`)
	require.Contains(t, text, `app_task_duration_seconds_bucket{`)
	require.Contains(t, text, `le="0.25"`)
	require.Contains(t, text, `service_name="billing"`)
	require.Contains(t, text, `service_version="abc123"`)
	require.Contains(t, text, "go_goroutines")
	require.Contains(t, text, "process_cpu_seconds_total")
	require.Contains(t, text, "go_memory_used_bytes")

	require.NoError(t, exp.Shutdown(context.Background()))

	_, err = http.Get("http://" + addr + "/") //nolint:bodyclose // the request must fail
	require.Error(t, err)
}

func BenchmarkCounterAdd(b *testing.B) {
	set, done, _ := newTestSet()
	metertest.New(b, set)

	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		done.Add(ctx, 1, "agent", meterkit.OutcomeOK)
	}
}

func BenchmarkHistogramRecord(b *testing.B) {
	set, _, took := newTestSet()
	metertest.New(b, set)

	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		took.Record(ctx, 0.2, meterkit.OutcomeOK)
	}
}
