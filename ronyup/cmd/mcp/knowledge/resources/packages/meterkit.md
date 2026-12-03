---
import_path: github.com/clubpay/ronykit/x/telemetry/meterkit
short_name: meterkit
---

OpenTelemetry MeterProvider with Prometheus exposure, plus a catalog of metric definitions. Use this instead of a raw OTel meter setup, and define every metric through a `Set` instead of calling `otel.Meter(...)` in feature code.

## Usage Hint

Exporter, wired from `pkg/runner` (not from a feature handler):

```go
exp, err := meterkit.NewExporter(
	meterkit.WithName("billing"),
	meterkit.WithResource(attribute.String("service.version", version)),
	meterkit.WithPrometheusServer(":2374", "/"),
	meterkit.WithRuntimeMetrics(),
)
exp.SetAsGlobal()
```

- `WithPrometheusServer(addr, path)` returns an error when the port cannot open, stops on `Shutdown`, and uses its own registry. `WithPrometheus(path, port)` is the older form: it ignores a port that cannot open.
- `WithResource(attrs...)` sets `service.name` from `WithName`. Without it the SDK reports `unknown_service`.
- `WithExtraReader(rd)` adds a reader, for example a periodic OTLP reader. `WithView(views...)` adds SDK views.

Catalog, one per code base (for example `pkg/metrics`):

```go
var Catalog = meterkit.NewSet("app")

var TaskCompleted = Catalog.Counter(meterkit.Def{
	Name:     "app_task_completed",          // exported as app_task_completed_total
	Unit:     meterkit.Count("task"),
	Desc:     "Tasks that reached a final state.",
	Labels:   []meterkit.Label{OriginLabel, meterkit.OutcomeLabel},
	Owner:    "task",
	Audience: meterkit.Operations | meterkit.Business,
})

TaskCompleted.Add(ctx, 1, OriginAgent, meterkit.OutcomeOK)
```

- Kinds: `Counter`, `UpDownCounter`, `Gauge`, `Histogram`, `ObservableGauge`. Label values are positional, in the order of `Def.Labels`.
- A label has a closed list (`Values`) or a bound (`Max`). A value outside the list is recorded as `meterkit.Other`, so free text cannot add series. Never use a user, tenant, task, or request id as a label.
- Names are snake_case without the unit and without `_total`: the exporter adds them. Units are `Seconds`, `Bytes`, `Ratio`, or `Count("thing")`. Never milliseconds.
- A histogram needs `Buckets`. Use a profile: `BucketsRPC`, `BucketsExternal`, `BucketsLLM`, `BucketsJob`, `BucketsLifecycle`. The SDK default buckets are useless for seconds.
- Use `meterkit.OutcomeLabel` for the result of an operation, and a second bounded label `reason` for the cause.
- Recording costs about 350 ns and allocates nothing.

Validate the catalog in a test, so a bad definition cannot be merged:

```go
require.Empty(t, metrics.Catalog.Validate(meterkit.DefaultRules("app_")))
```

`Catalog.Export()` returns the catalog for JSON: write it to a golden file for a reference page or a dashboard generator.

Test what a feature records with `meterkit/metertest`:

```go
rec := metertest.New(t, metrics.Catalog)
// run the code
require.Equal(t, int64(1), rec.Count(metrics.TaskCompleted.Def(), "agent", meterkit.OutcomeOK))
```

Tests that share a Set must not run in parallel.

Standard service metrics, with the same names in every service, are in `meterkit/stdmetrics`: `std := stdmetrics.New(Catalog, "app_")` gives `std.Server` and `std.Client` (HTTP request time by route or peer and status class), `std.Panics`, `std.BuildInfo(version, commit)`, and `std.Pools(names...)`.
