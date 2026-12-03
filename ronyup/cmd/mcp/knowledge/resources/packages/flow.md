---
import_path: github.com/clubpay/ronykit/flow
short_name: flow
---

Type-safe Temporal orchestration. The **only** allowed way to write durable workflows in service code. Never import `go.temporal.io/sdk`
(denied by depguard).

## Usage Hint

```go
backend, err := flow.NewBackend(flow.BackendConfig{
	HostPort: cfg.TemporalHostPort, Namespace: cfg.TemporalNamespace, TaskQueue: cfg.TemporalTaskQueue,
	Credentials: flow.NewAPIKeyStaticCredentials(cfg.TemporalAPIKey), // omit for unauthenticated local Temporal
})
sdk := flow.NewSDK(flow.SDKConfig{DefaultBackend: backend, Logger: logger})
sdk.InitWithState(app)
sdk.Start() // service Start(); sdk.Stop() on Shutdown
```

Credentials: `flow.NewAPIKeyStaticCredentials`, `flow.NewAPIKeyDynamicCredentials`, or `flow.NewMTLSCredentials`. Do not import `go.temporal.io/sdk/client` to build them. Non-retryable activity failures use `flow.NewNonRetryableApplicationError`. Child close behavior uses `flow.ParentClosePolicyAbandon` (and the other `ParentClosePolicy*` constants).

Metrics: set `MetricsHandler: flow.NewOTelMetricsHandler(nil)` in `flow.BackendConfig` to record the Temporal client and worker metrics (`temporal_*`) on the global OpenTelemetry meter that meterkit installs. Do not import `go.temporal.io/sdk/contrib/opentelemetry` to build one.

- Workflows: `flow.NewWorkflow[REQ, RES, STATE](name, group, fn)` — orchestration only (timers, selectors, activities). No I/O.
- Activities: `flow.NewActivity[REQ, RES, STATE](name, group, fn)` — side effects via `ctx.S()`.
- Versioning: `ctx.GetVersion("v1", flow.DefaultVersion, 1)` — use `flow.DefaultVersion`, not `workflow.DefaultVersion`.
- Long loops: `return nil, ctx.ContinueAsNewError(updatedReq)`.

**When NOT:** request/response HTTP handlers, one-shot background jobs that are not durable, or anything that belongs in `internal/app`.
Use the `write-workflow` prompt for full snippets. Read `architecture/flow-workflows`.
