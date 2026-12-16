# flow

`flow` is a type-safe Go wrapper around the [Temporal](https://temporal.io) SDK. It uses Go generics for workflows, activities, signals, channels, futures, and selectors. Concrete request, response, and state types replace raw `interface{}` values.

```
go get github.com/clubpay/ronykit/flow
```

## Why flow?

The Temporal Go SDK uses `interface{}` for many inputs, outputs, and context values. `flow` replaces these values with Go generics. This design provides these benefits:

- The compiler checks workflow and activity signatures.
- A typed `STATE` parameter supplies shared application state, including database pools, configuration, and clients. Global variables are not necessary.
- Channels, futures, and selectors carry their payload type. Manual type assertions are not necessary.
- The package includes encrypted payloads, search attributes, and scheduler migration.

## Core Concepts

### SDK

`SDK` is the top-level entry point. It owns one or two `Backend` instances, registers all workflows and activities, and starts the Temporal worker.

```go
backend, err := flow.NewBackend(flow.BackendConfig{
	HostPort:  "localhost:7233",
	Namespace: "my-namespace",
	Group:     "my-group",
	TaskQueue: "my-task-queue",
	Logger:    flow.NewZapAdapter(zapLogger),
})

sdk := flow.NewSDK(flow.SDKConfig{
	Logger:         flow.NewZapAdapter(zapLogger),
	DefaultBackend: backend,
})

sdk.Init() // register workflows/activities that use flow.EMPTY as state
// sdk.InitWithState(myState)  // register workflows/activities that use a custom state type

err = sdk.Start() // start the worker
defer sdk.Stop()
```

### Backend

`Backend` wraps a Temporal client and worker for one cluster. Create it with `NewBackend`. It supports automatic namespace creation, TLS, and custom `DataConverter` values. It also supplies a default `FailureConverter` for `*rony/errs.Error` and passes through `WorkerOptions`.

```go
backend, err := flow.NewBackend(flow.BackendConfig{
	HostPort:      "temporal.example.com:7233",
	Secure:        true, // enables TLS; API key credentials enable it when unset
	Namespace:     "production",
	Group:         "payments",
	TaskQueue:     "payment-tasks",
	Credentials:   flow.NewAPIKeyStaticCredentials(apiKey),
	DataConverter: flow.EncryptedDataConverter("my-secret-key"),
	Logger:        flow.NewZapAdapter(zapLogger),
	WorkerOptions: flow.WorkerOptions{
		MaxConcurrentActivityExecutionSize: 100,
	},
	// FailureConverter is optional; defaults to flow.DefaultFailureConverter()
})
```

`NewAPIKeyDynamicCredentials` calls a function on every request so the key can rotate without reconnecting. `NewMTLSCredentials` authenticates with a client certificate. Leave `Credentials` unset for a local server that does not require auth.

API key credentials turn TLS on when `Secure` is false. Set `TLSDisabled` to send them over a plaintext connection, for example to an in-cluster Temporal frontend; it cannot be combined with `Secure`. `NewBackend` describes the namespace and registers it when it is missing, with the same connection and credentials as the client. Set `SkipNamespaceRegistration` when the namespace is managed elsewhere.

```go
backend, err := flow.NewBackend(flow.BackendConfig{
	HostPort:                  "temporal-frontend:7233",
	TLSDisabled:               true,
	SkipNamespaceRegistration: true,
	Namespace:                 "agents",
	TaskQueue:                 "agent-tasks",
	Credentials:               flow.NewAPIKeyDynamicCredentials(tokenSource),
})
```

Worker deployment versioning is configured on `WorkerOptions`. `UseVersioning` and `Version` are set together. Set `DefaultVersioningBehavior` or every workflow must declare a behavior, or registration fails.

```go
flow.WorkerOptions{
	DeploymentOptions: flow.DeploymentOptions{
		UseVersioning: true,
		Version: flow.WorkerDeploymentVersion{
			DeploymentName: "payments",
			BuildID:        "2026-11-01",
		},
		DefaultVersioningBehavior: flow.VersioningBehaviorPinned,
	},
}
```

### Workflow

A workflow is defined with three type parameters: `REQ` (input), `RES` (output), and `STATE` (shared application state). Workflows self-register when constructed.

```go
var MyWorkflow = flow.NewWorkflow[MyRequest, MyResponse, flow.EMPTY](
	"MyWorkflow", "my-group",
	func(ctx *flow.WorkflowContext[MyRequest, MyResponse, flow.EMPTY], req MyRequest) (*MyResponse, error) {
		// Execute activities, use timers, handle signals, etc.
		result, err := myActivity.Execute(ctx.Context(), req, flow.ExecuteActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
		}).Get(ctx.Context())
		if err != nil {
			return nil, err
		}

		return result, nil
	},
)
```

#### Chain Workflow

For pipelines where each activity receives the same data type, transforms it, and passes the result to the next step (visitor-style), use `NewChainWorkflow`. Activities must use `DATA` for both request and response:

```go
type OrderData struct {
	ID     string
	Status string
	Total  int64
}

var ValidateOrder = flow.NewActivity[OrderData, OrderData, flow.EMPTY](
	"ValidateOrder", "orders",
	func(ctx *flow.ActivityContext[OrderData, OrderData, flow.EMPTY], data OrderData) (*OrderData, error) {
		// validate and return updated data
		return &data, nil
	},
)

var ChargePayment = flow.NewActivity[OrderData, OrderData, flow.EMPTY](
	"ChargePayment", "orders",
	func(ctx *flow.ActivityContext[OrderData, OrderData, flow.EMPTY], data OrderData) (*OrderData, error) {
		// charge and return updated data
		return &data, nil
	},
)

var ProcessOrderChain = flow.NewChainWorkflow[OrderData, flow.EMPTY](
	"ProcessOrderChain", "orders",
	flow.ChainStepOf(ValidateOrder, flow.ExecuteActivityOptions{StartToCloseTimeout: 30 * time.Second}),
	flow.ChainStepOf(ChargePayment, flow.ExecuteActivityOptions{StartToCloseTimeout: time.Minute}),
)

// Or with shared options for every step:
var ProcessOrderChain = flow.NewChainWorkflowWithOptions[OrderData, flow.EMPTY](
	"ProcessOrderChain", "orders",
	flow.ExecuteActivityOptions{StartToCloseTimeout: 30 * time.Second},
	ValidateOrder, ChargePayment,
)

// Or pass raw functions - ToActivity registers each step as an activity:
var ProcessOrderChain = flow.NewChainWorkflow[OrderData, flow.EMPTY](
	"ProcessOrderChain", "orders",
	flow.ChainStepFunc[OrderData, flow.EMPTY]("ValidateOrder", "orders",
		func(ctx context.Context, data OrderData) (OrderData, error) {
			// validate and return updated data
			return data, nil
		},
		flow.ExecuteActivityOptions{StartToCloseTimeout: 30 * time.Second},
	),
	flow.ChainStepFunc[OrderData, flow.EMPTY]("ChargePayment", "orders",
		func(ctx context.Context, data OrderData) (OrderData, error) {
			// charge and return updated data
			return data, nil
		},
		flow.ExecuteActivityOptions{StartToCloseTimeout: time.Minute},
	),
)

// Use ChainStepActivityFunc when a step needs typed activity state:
flow.ChainStepActivityFunc[OrderData, *AppState]("NotifyCustomer", "orders",
	func(ctx *flow.ActivityContext[OrderData, OrderData, *AppState], data OrderData) (OrderData, error) {
		_ = ctx.State()
		return data, nil
	},
	flow.ExecuteActivityOptions{StartToCloseTimeout: 30 * time.Second},
)
```

Use `NewWorkflowNoResult` for workflows that do not return a result:

```go
var FireAndForget = flow.NewWorkflowNoResult[MyRequest, flow.EMPTY](
	"FireAndForget", "my-group",
	func(ctx *flow.WorkflowContext[MyRequest, flow.EMPTY, flow.EMPTY], req MyRequest) error {
		// ...
		return nil
	},
)
```

**Executing a workflow** (from application code, outside a workflow):

```go
run, err := MyWorkflow.Execute(ctx, req, flow.ExecuteWorkflowOptions{
	ID:                       "order-123",
	WorkflowExecutionTimeout: 24 * time.Hour,
})

// Wait for the result
result, err := run.Get(ctx)
```

**Executing as a child workflow** (from within another workflow):

```go
future := ChildWorkflow.ExecuteAsChild(ctx.Context(), childReq, flow.ExecuteChildWorkflowOptions{
	WorkflowID:               "child-order-123",
	WorkflowExecutionTimeout: time.Hour,
})
result, err := future.Get(ctx.Context())
```

### Activity

Activities follow the same three-type-parameter pattern. They also self-register on construction.

```go
var ProcessPayment = flow.NewActivity[PaymentReq, PaymentRes, flow.EMPTY](
	"ProcessPayment", "my-group",
	func(ctx *flow.ActivityContext[PaymentReq, PaymentRes, flow.EMPTY], req PaymentReq) (*PaymentRes, error) {
		// Use ctx.Context() for the standard context.Context
		// Use ctx.State() to access the typed shared state
		return &PaymentRes{Success: true}, nil
	},
)
```

**Executing an activity** from a workflow:

```go
future := ProcessPayment.Execute(ctx.Context(), paymentReq, flow.ExecuteActivityOptions{
	StartToCloseTimeout:    30 * time.Second,
	ScheduleToCloseTimeout: time.Hour,
	RetryPolicy: &flow.RetryPolicy{
		MaximumAttempts: 3,
	},
})
result, err := future.Get(ctx.Context())
```

**Local activities** run in the same process as the workflow, skipping the task queue:

```go
future := ProcessPayment.ExecuteLocal(ctx.Context(), req, flow.ExecuteActivityOptions{
	StartToCloseTimeout: 5 * time.Second,
})
```

**Standalone activities** run outside a workflow. The caller does not import the Temporal SDK. `TaskQueue` defaults to the activity backend. An empty `ID` is generated.

```go
run, err := ProcessPayment.ExecuteStandalone(ctx, paymentReq, flow.StartActivityOptions{
	ID:                       "payment-123",
	StartToCloseTimeout:      30 * time.Second,
	ActivityIDConflictPolicy: flow.ActivityIDConflictPolicyUseExisting,
})
if err != nil {
	return err
}

result, err := run.Get(ctx)

// Cancel or terminate a run that is still open.
_ = run.Cancel(ctx, "customer left")

// An empty run ID selects the latest execution of that activity ID.
again := ProcessPayment.Handle("payment-123", "")
result, err = again.Get(ctx)
```

#### Activity Factories

When an activity's implementation depends on runtime state (e.g., a database connection), use `NewActivityFactory` or `ToActivityFactory`:

```go
var SendEmail = flow.NewActivityFactory[EmailReq, EmailRes, *AppState](
	"SendEmail", "my-group",
	func(s *AppState) flow.ActivityFunc[EmailReq, EmailRes, *AppState] {
		return func(ctx *flow.ActivityContext[EmailReq, EmailRes, *AppState], req EmailReq) (*EmailRes, error) {
			err := s.Mailer.Send(req.To, req.Subject, req.Body)
			return &EmailRes{Sent: err == nil}, err
		}
	},
)
```

### Shared State

The `STATE` type parameter threads application dependencies (DB pools, configs, HTTP clients) into workflows and activities without globals.

```go
type AppState struct {
	DB     *sql.DB
	Mailer *mailer.Client
}

var myWorkflow = flow.NewWorkflowWithState[Req, Res, *AppState](
	"MyWorkflow", "my-group", &AppState{},
	func(ctx *flow.WorkflowContext[Req, Res, *AppState], req Req) (*Res, error) {
		// ctx.State() returns *AppState
		return nil, nil
	},
)

// At startup:
sdk.InitWithState(&AppState{DB: db, Mailer: mailer})
```

You can also retrieve the state inside a raw `context.Context` using the generic helper:

```go
state := flow.GetState[*AppState](ctx)
```

## Workflow Primitives

### Future

`Future[T]` is a type-safe wrapper around `workflow.Future`. Activity and child-workflow executions return a future that is resolved asynchronously.

```go
f := myActivity.Execute(ctx.Context(), req, opts)

if f.IsReady() {
	result, err := f.Get(ctx.Context())
}
```

### Channel

`Channel[T]` provides type-safe, deterministic communication within a workflow.

```go
ch := flow.NewChannel[string](ctx.Context())

// Send (blocks until received)
ch.Send(ctx.Context(), "hello")

// Receive (blocks until sent)
value, more := ch.Receive(ctx.Context())

// Non-blocking variants
value, ok := ch.ReceiveAsync()
ch.SendAsync("world")
```

Buffered and named variants are available:

```go
flow.NewBufferedChannel[int](ctx.Context(), 10)
flow.NewNamedChannel[int](ctx.Context(), "my-channel")
flow.NewNamedBufferedChannel[int](ctx.Context(), "my-channel", 10)
```

### Signal

`Signal[T]` models external events sent to a running workflow.

```go
var OrderCancelled = flow.Signal[CancelPayload]{Name: "order-cancelled"}

// Inside a workflow - receive signals
ch := OrderCancelled.GetChannel(ctx.Context())
payload, more := ch.Receive(ctx.Context())

// From outside or another workflow - send a signal
OrderCancelled.Send(ctx.Context(), targetWorkflowID, CancelPayload{Reason: "user-request"})

// From application code (outside workflow context)
sdk.Signal(ctx, "workflow-id", "order-cancelled", CancelPayload{Reason: "timeout"})
```

### SignalChannel

`SignalChannel[T]` is a receive-only channel obtained from a `Signal`. It supports the same `Receive`, `ReceiveAsync`, `ReceiveWithTimeout`, and `ReceiveAsyncWithMoreFlag` methods as `Channel[T]`.

### Selector

`Selector` multiplexes across channels and futures, similar to Go's `select` statement but deterministic for replay.

```go
sel := ctx.Selector()

flow.SelectorAddReceive(sel, signalCh, func(ch flow.SignalChannel[Payload], more bool) {
	val, _ := ch.Receive(ctx.Context())
	// handle val
})

flow.SelectorAddFuture(sel, activityFuture, func(f flow.Future[Result]) {
	result, err := f.Get(ctx.Context())
	// handle result
})

sel.Select(ctx.Context())
```

### WaitGroup

`WaitGroup` (aliased from `workflow.WaitGroup`) coordinates concurrent workflow goroutines.

```go
wg := ctx.WaitGroup()
wg.Add(2)

ctx.Go(func(gCtx flow.Context) {
	defer wg.Done(gCtx)
	// work...
})

ctx.Go(func(gCtx flow.Context) {
	defer wg.Done(gCtx)
	// work...
})

wg.Wait(ctx.Context())
```

### Timers and Sleep

```go
// Deterministic sleep
ctx.Sleep(5 * time.Minute)

// Timer as a future (can be used with Selector or cancelled)
timerFuture := ctx.Timer(10 * time.Minute)
```

### SideEffect and MutableSideEffect

Execute non-deterministic logic (e.g., UUID generation) safely within a workflow:

```go
id, err := flow.SideEffect(ctx.Context(), func() string {
	return uuid.New().String()
})

val, err := flow.MutableSideEffect(ctx.Context(), "config-flag", func() bool {
	return fetchFeatureFlag()
})
```

### Versioning

Use `GetVersion` to safely introduce backward-compatible changes to running workflows:

```go
v := ctx.GetVersion("change-id", flow.DefaultVersion, 1)
if v == 1 {
	// new logic
} else {
	// old logic
}
```

### ContinueAsNew

Restart a workflow with new history to prevent unbounded event growth:

```go
return nil, ctx.ContinueAsNewError(newReq)
```

## Scheduling

The SDK provides a full scheduling API on top of Temporal's schedule primitives.

```go
// Create a schedule that runs every hour
handle, err := sdk.CreateSchedule(ctx, flow.CreateScheduleRequest{
	ID: "hourly-cleanup",
	Action: flow.ScheduleAction{
		WorkflowName: "CleanupWorkflow",
		WorkflowArg:  CleanupReq{MaxAge: 24 * time.Hour},
	},
	Spec: flow.ScheduleSpec{
		Intervals: []flow.ScheduleIntervalSpec{
			{Period: time.Hour},
		},
	},
	OverlapPolicy: flow.ScheduleOverlapPolicySkip,
})

// Calendar-based scheduling
handle, err := sdk.CreateSchedule(ctx, flow.CreateScheduleRequest{
	ID: "daily-report",
	Action: flow.ScheduleAction{
		WorkflowName: "DailyReportWorkflow",
		WorkflowArg:  ReportReq{},
	},
	Spec: flow.ScheduleSpec{
		Calendars: []flow.ScheduleCalendarSpec{
			{Hour: 9, Minute: 0}, // 09:00:00; clock zeros are kept
			// DaysOfWeek: []time.Weekday{time.Sunday}, // optional; DayOfWeek: 0 cannot express Sunday
		},
	},
})

// Manage schedules
sdk.TogglePause(ctx, "hourly-cleanup", true)  // pause
sdk.TogglePause(ctx, "hourly-cleanup", false) // unpause
sdk.Trigger(ctx, "hourly-cleanup")            // trigger immediately
sdk.DeleteSchedule(ctx, "hourly-cleanup")     // delete
sdk.GetSchedule(ctx, "hourly-cleanup")        // get handle
iter, err := sdk.ListSchedules(ctx, "", 100)  // list all
```

### Schedule Overlap Policies

| Policy                                | Behavior                                                  |
|---------------------------------------|-----------------------------------------------------------|
| `ScheduleOverlapPolicySkip`           | Skip if already running (default)                         |
| `ScheduleOverlapPolicyBufferOne`      | Buffer one start                                          |
| `ScheduleOverlapPolicyBufferAll`      | Buffer all starts                                         |
| `ScheduleOverlapPolicyCancelOther`    | Cancel the running workflow, start new after cancellation |
| `ScheduleOverlapPolicyTerminateOther` | Terminate running, start immediately                      |
| `ScheduleOverlapPolicyAllowAll`       | Allow concurrent executions                               |

## Searching and Inspecting Workflows

```go
// Search workflows with a visibility query
res, err := sdk.SearchWorkflows(ctx, flow.SearchWorkflowRequest{
	Query: flow.AND(
		flow.EQ(flow.WorkflowFilterWorkflowType, "MyWorkflow"),
		flow.EQ(flow.WorkflowFilterExecutionStatus, flow.ExecutionStatusRunning),
	),
})

// Count workflows grouped by status
counts, err := sdk.CountWorkflows(ctx, flow.CountWorkflowRequest{
	Query: flow.EQ(flow.WorkflowFilterWorkflowType, "MyWorkflow"),
})
// counts.Total, counts.Counts["Running"], counts.Counts["Completed"], ...

// Get workflow history
history, err := sdk.GetWorkflowHistory(ctx, flow.GetWorkflowHistoryRequest{
	WorkflowID: "order-123",
})

// Describe a workflow execution
desc, err := sdk.DescribeWorkflowExecution(ctx, flow.DescribeWorkflowExecutionRequest{
	WorkflowID: "order-123",
})

// Cancel a workflow
sdk.CancelWorkflow(ctx, flow.CancelWorkflowRequest{WorkflowID: "order-123"})
```

### Workflow Filter Query Builder

Build visibility queries with a composable builder:

```go
q := flow.AND(
	flow.EQ(flow.WorkflowFilterWorkflowType, "OrderWorkflow"),
	flow.OR(
		flow.EQ(flow.WorkflowFilterExecutionStatus, flow.ExecutionStatusRunning),
		flow.EQ(flow.WorkflowFilterExecutionStatus, flow.ExecutionStatusFailed),
	),
)
// Result: WorkflowType = 'OrderWorkflow' AND (ExecutionStatus = 'Running' OR ExecutionStatus = 'Failed')

flow.StartsWith(flow.WorkflowFilterWorkflowId, "order-")
flow.IN(flow.WorkflowFilterExecutionStatus, flow.ExecutionStatusRunning, flow.ExecutionStatusFailed)
flow.GT(flow.WorkflowFilterWorkflowId, "order-100")
flow.LT(flow.WorkflowFilterWorkflowId, "order-200")
```

## Search Attributes

Helpers for creating typed search attributes to attach to workflow executions:

```go
attrs := flow.NewSearchAttributes(
	flow.AttrString("customer", "acme-corp"),
	flow.AttrInt64("priority", 1),
	flow.AttrBool("express", true),
	flow.AttrKeyword("region", "us-east-1"),
	flow.AttrKeywords("tags", []string{"urgent", "vip"}),
	flow.AttrFloat64("score", 0.9),
	flow.AttrTime("due", dueAt),
)

run, err := MyWorkflow.Execute(ctx, req, flow.ExecuteWorkflowOptions{
	ID:               "order-123",
	SearchAttributes: attrs,
})
```

## Payload encryption

`flow` includes an AES-GCM data converter with zlib compression. The converter encrypts payloads before Temporal stores them. Use a 16, 24, or 32 byte key directly as the AES key. Other key lengths are derived with SHA-256.

The converter returns encryption failures. It never stores plaintext as a fallback.

Decryption uses a lenient policy for unreadable payloads. Examples include plaintext history from before encryption was enabled and payloads sealed with a rotated key. The converter passes these payloads through unchanged instead of failing the batch. One unreadable payload cannot stall a workflow task or prevent the Web UI from displaying data. Pass-through applies to the whole payload. The converter never returns partially decrypted data.

```go
backend, err := flow.NewBackend(flow.BackendConfig{
	// ...
	DataConverter: flow.EncryptedDataConverter("my-32-byte-secret-key"),
})
```

### Codec server

The `codecserver` sub-package exposes an HTTP service compatible with Temporal's [Codec Server protocol](https://docs.temporal.io/production-deployment/data-encryption). Configure the Temporal Web UI to use this endpoint for payload decryption.

Handlers read `X-Namespace` from the incoming request header. They set the CORS headers required by the Web UI for `POST` and `OPTIONS` on `/encode` and `/decode`. If the gateway also enables CORS, include `X-Namespace` in the allowed headers.

```go
import "github.com/clubpay/ronykit/flow/codecserver"

svc := codecserver.NewService("/temporal-codec", map[string]string{
    "production": "my-secret-key",
    "*":          "fallback-key",  // wildcard namespace
})

// Register svc.Desc() with a RonyKit EdgeServer
```

## Cluster migration

A deprecating backend keeps old workflows running during migration between Temporal clusters. Schedulers move to the new cluster.

```go
sdk := flow.NewSDK(flow.SDKConfig{
	DefaultBackend:     newBackend,
	DeprecatingBackend: oldBackend,
})
```

`Start()` migrates schedulers from the old backend to the new backend in the background. `Stop()` cancels the migration and waits for it to finish. Old workflows continue on the deprecating backend until completion. `SDK.Signal` sends to the deprecating backend when the default backend reports the workflow as not found. Use `SchedulerMigrator` directly for manual control:

```go
m := flow.NewSchedulerMigrator(oldBackend, newBackend)
err := m.Migrate(ctx, true, func(ctx context.Context, sch *flow.ScheduleEntry) flow.MigrateCheckResult {
	// Return Ignore: true to skip specific schedules
	return flow.MigrateCheckResult{}
})
```

The migrator retries schedules skipped by the check function in later rounds. A schedule skipped because it was about to fire migrates after it settles. `Migrate` waits one minute between rounds and stops after ten rounds. The returned error names schedules left on the source cluster. Use `WithRetry(interval, rounds)` to change these limits.

## Logging

`flow` includes a Zap adapter that implements Temporal's `log.Logger` interface:

```go
logger := flow.NewZapAdapter(zap.Must(zap.NewProduction()))
```

## Error utilities

`NewBackend` installs `flow.DefaultFailureConverter()` on the Temporal client by default. The worker inherits this converter from the client.

The converter uses `errmarshalling` to preserve `*rony/errs.Error` values across activity, workflow, and client boundaries. `errors.As(err, &(*errs.Error))` and `errs.Code(err)` continue to work after Temporal propagates failures.

Business-domain `errs` codes are non-retryable in Temporal failures. Examples are `NotFound`, `InvalidArgument`, and `PermissionDenied`. Infrastructure codes such as `Unavailable` and `Internal` remain retryable.

```go
import "github.com/clubpay/ronykit/rony/errs"

// Optional override when constructing a backend
backend, err := flow.NewBackend(flow.BackendConfig{
	HostPort:         "localhost:7233",
	Namespace:        "my-namespace",
	TaskQueue:        "my-task-queue",
	FailureConverter: flow.DefaultFailureConverter(),
})

// In an activity
return errs.B().Code(errs.NotFound).Msg("order not found").Err()

// In a workflow after activity.Get(...)
var domainErr *errs.Error
if errors.As(err, &domainErr) {
	switch errs.Code(err) {
	case errs.NotFound:
		// handle missing entity without retries
	}
}
```

```go
// Wrap errors with the current OpenTelemetry trace ID for correlation
err = flow.WrapError(ctx, err)

// Check if an error is a Temporal ApplicationError
ok, appErr := flow.IsApplicationError(err)

// Return a non-retryable failure from an activity
return nil, flow.NewNonRetryableApplicationError("invalid order", "InvalidOrder", err)

if flow.IsCanceledError(err) {
	return nil
}
```

## Workflow ID Policies

### Reuse Policy (for completed workflows)

| Policy                                          | Behavior                                                |
|-------------------------------------------------|---------------------------------------------------------|
| `WorkflowIdReusePolicyAllowDuplicate`           | Always allow reuse                                      |
| `WorkflowIdReusePolicyAllowDuplicateFailedOnly` | Allow reuse only if last run failed/cancelled/timed-out |
| `WorkflowIdReusePolicyRejectDuplicate`          | Never allow reuse                                       |
| `WorkflowIdReusePolicyTerminateIfRunning`       | Allow reuse and terminate if still running              |

### Conflict Policy (for running workflows)

| Policy                                      | Behavior                      |
|---------------------------------------------|-------------------------------|
| `WorkflowIdConflictPolicyFail`              | Return error (default)        |
| `WorkflowIdConflictPolicyUseExisting`       | Return handle to existing run |
| `WorkflowIdConflictPolicyTerminateExisting` | Terminate existing, start new |

### Parent Close Policy (child workflows)

Set `ParentClosePolicy` on `ExecuteChildWorkflowOptions`.

| Policy                             | Behavior                                                |
|------------------------------------|---------------------------------------------------------|
| `ParentClosePolicyTerminate`       | Terminate the child when the parent closes (default)    |
| `ParentClosePolicyAbandon`         | Leave the child running                                 |
| `ParentClosePolicyRequestCancel`   | Request cancellation of the child                       |

## Testing

`flow/flowtest` runs workflows and activities in memory. Tests import `flow` and `flow/flowtest` only.

Call `Init` or `InitWithState` before `Execute`, `OnActivity`, or `OnWorkflow`. One environment runs one workflow; create another environment for the next `Execute`. Set `Group` to the group under test so the environment does not register definitions from other tests.

```go
env := flowtest.NewWorkflowEnv(flowtest.Config{Group: "my-group"})
env.InitWithState(appState)

flowtest.OnActivity(env, ProcessPayment).Return(&PaymentRes{Success: true}, nil)

result, err := flowtest.Execute(env, MyWorkflow, req)
env.AssertExpectations(t)
```

`OnActivity` and `OnWorkflow` match any request. Pass one value to match that request. `Once`, `Times`, `Maybe`, `Never`, and `After` constrain the expectation.

```go
env.After(time.Minute, func() {
	flowtest.Signal(env, OrderCancelled, CancelPayload{Reason: "user-request"})
})

env.IgnoreExternalSignals() // signals sent to workflows outside this test
```

`NewActivityEnv` runs an activity without a workflow. The state passed to the first `ExecuteActivity` call is the state the activity sees.

```go
env := flowtest.NewActivityEnv(flowtest.Config{Group: "my-group"})
env.SetHeartbeatDetails(42)
got, err := flowtest.ExecuteActivity(env, ProcessPayment, flow.EMPTY{}, paymentReq)
```

## Requirements

- Go 1.25+
- A running Temporal server
