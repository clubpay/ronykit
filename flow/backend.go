package flow

import (
	"context"
	"crypto/tls"
	"time"

	"github.com/nexus-rpc/sdk-go/nexus"
	"go.temporal.io/api/namespace/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"
)

type Backend interface { //nolint:interfacebloat
	worker.Registry

	ExecuteWorkflow(
		ctx context.Context,
		options StartWorkflowOptions,
		workflow any,
		args ...any,
	) (client.WorkflowRun, error)
	StartWorkflow(
		options StartWorkflowOptions, workflow any, args ...any,
	) WithStartWorkflowOperation
	TaskQueue() string
	Namespace() string
	Group() string
	Start() error
	Stop()
	Client() Client
	ScheduleClient() ScheduleClient
	UpdateWorkflowRetentionPeriod(ctx context.Context, d time.Duration) error
	DataConverter() DataConverter
}

type BackendConfig struct {
	HostPort         string
	Secure           bool
	Namespace        string
	Group            string
	TaskQueue        string
	DataConverter    DataConverter
	FailureConverter FailureConverter
	Credentials      Credentials
	Logger           Logger
	WorkerOptions    WorkerOptions
	// MetricsHandler receives the metrics of the Temporal client and worker
	// (task latency, workflow and activity failures, poller counts). Nil
	// records nothing. NewOTelMetricsHandler returns one for OpenTelemetry.
	MetricsHandler MetricsHandler
	// TLSDisabled keeps the connection plaintext even when Credentials would
	// turn TLS on (API key credentials do when Secure is false). Use it only
	// on a trusted network, such as an in-cluster Temporal frontend, because
	// the credentials travel unencrypted. It cannot be set together with Secure.
	TLSDisabled bool
	// SkipNamespaceRegistration stops NewBackend from describing Namespace and
	// registering it when it is missing. Set it when the namespace is managed
	// elsewhere, or when these credentials may not register namespaces.
	SkipNamespaceRegistration bool
}

// GroupMatcher selects which workflow and activity groups a backend registers.
// Backends that do not implement it register entities whose group equals Group.
type GroupMatcher interface {
	MatchesGroup(group string) bool
}

func backendAcceptsGroup(b Backend, group string) bool {
	if m, ok := b.(GroupMatcher); ok {
		return m.MatchesGroup(group)
	}

	return b.Group() == group
}

var _ Backend = (*realBackend)(nil)

type realBackend struct {
	l     log.Logger
	mh    client.MetricsHandler
	cli   client.Client
	creds client.Credentials
	dc    converter.DataConverter
	fc    converter.FailureConverter
	w     worker.Worker
	wOpts worker.Options

	ns       string
	group    string
	taskQ    string
	hostport string
	secure   bool

	tlsDisabled bool
	skipNSReg   bool
}

func NewBackend(cfg BackendConfig) (Backend, error) {
	// This worker option is forced to be true according to temporal-go-sdk.
	cfg.WorkerOptions.DisableRegistrationAliasing = true

	fc := cfg.FailureConverter
	if fc == nil {
		fcOpts := make([]FailureConverterOption, 0, 1)
		if cfg.DataConverter != nil {
			fcOpts = append(fcOpts, WithFailureConverterDataConverter(cfg.DataConverter))
		}

		fc = DefaultFailureConverter(fcOpts...)
	}

	b := &realBackend{
		l:        cfg.Logger,
		mh:       cfg.MetricsHandler,
		dc:       cfg.DataConverter,
		fc:       fc,
		creds:    cfg.Credentials,
		ns:       cfg.Namespace,
		group:    cfg.Group,
		taskQ:    cfg.TaskQueue,
		hostport: cfg.HostPort,
		secure:   cfg.Secure,
		wOpts:    cfg.WorkerOptions,

		tlsDisabled: cfg.TLSDisabled,
		skipNSReg:   cfg.SkipNamespaceRegistration,
	}

	err := b.init()
	if err != nil {
		return nil, err
	}

	return b, nil
}

// namespaceRegistrationTimeout bounds the describe and register calls that
// NewBackend makes, so an unreachable server cannot block it for long.
const namespaceRegistrationTimeout = 10 * time.Second

func (r *realBackend) init() error {
	connOpt := client.ConnectionOptions{TLSDisabled: r.tlsDisabled}
	if r.secure {
		connOpt.TLS = &tls.Config{}
	}

	clientOpt := client.Options{
		HostPort:          r.hostport,
		ConnectionOptions: connOpt,
		Namespace:         r.ns,
		DataConverter:     r.dc,
		FailureConverter:  r.fc,
		Credentials:       r.creds,
		Logger:            r.l,
		MetricsHandler:    r.mh,
	}

	var err error

	r.cli, err = client.NewLazyClient(clientOpt)
	if err != nil {
		return err
	}

	if !r.skipNSReg {
		r.ensureNamespace()
	}

	r.w = worker.New(
		r.cli,
		r.taskQ,
		r.wOpts,
	)

	return nil
}

// ensureNamespace registers the namespace when it cannot be described.
// Namespace calls go through the main client, so they use its TLS settings and
// credentials. Errors are ignored, as before: the namespace may already exist
// or be managed elsewhere.
func (r *realBackend) ensureNamespace() {
	ctx, cancel := context.WithTimeout(context.Background(), namespaceRegistrationTimeout)
	defer cancel()

	svc := r.cli.WorkflowService()

	_, err := svc.DescribeNamespace(ctx, &workflowservice.DescribeNamespaceRequest{Namespace: r.ns})
	if err == nil {
		return
	}

	_, _ = svc.RegisterNamespace(
		ctx,
		&workflowservice.RegisterNamespaceRequest{
			Namespace:                        r.ns,
			WorkflowExecutionRetentionPeriod: &durationpb.Duration{Seconds: 72 * 3600},
		},
	)
}

func (r *realBackend) RegisterWorkflow(w any) {
	r.w.RegisterWorkflow(w)
}

func (r *realBackend) RegisterWorkflowWithOptions(w any, options workflow.RegisterOptions) {
	r.w.RegisterWorkflowWithOptions(w, options)
}

func (r *realBackend) RegisterDynamicWorkflow(w any, options workflow.DynamicRegisterOptions) {
	r.w.RegisterDynamicWorkflow(w, options)
}

func (r *realBackend) RegisterActivity(a any) {
	r.w.RegisterActivity(a)
}

func (r *realBackend) RegisterActivityWithOptions(a any, options activity.RegisterOptions) {
	r.w.RegisterActivityWithOptions(a, options)
}

func (r *realBackend) RegisterDynamicActivity(a any, options activity.DynamicRegisterOptions) {
	r.w.RegisterDynamicActivity(a, options)
}

func (r *realBackend) RegisterNexusService(service *nexus.Service) {
	r.w.RegisterNexusService(service)
}

func (r *realBackend) ExecuteWorkflow(
	ctx context.Context, options client.StartWorkflowOptions, workflow any, args ...any,
) (client.WorkflowRun, error) {
	return r.cli.ExecuteWorkflow(ctx, options, workflow, args...)
}

func (r *realBackend) StartWorkflow(
	options client.StartWorkflowOptions, workflow any, args ...any,
) client.WithStartWorkflowOperation {
	return r.cli.NewWithStartWorkflowOperation(options, workflow, args...)
}

func (r *realBackend) TaskQueue() string {
	return r.taskQ
}

func (r *realBackend) Namespace() string {
	return r.ns
}

func (r *realBackend) Group() string {
	return r.group
}

func (r *realBackend) Start() error {
	return r.w.Start()
}

func (r *realBackend) Stop() {
	r.w.Stop()
}

func (r *realBackend) ScheduleClient() client.ScheduleClient {
	return r.cli.ScheduleClient()
}

func (r *realBackend) Client() client.Client {
	return r.cli
}

func (r *realBackend) DataConverter() DataConverter {
	return r.dc
}

type UpdateNamespaceRequest struct {
	Description                      *string
	WorkflowExecutionRetentionPeriod *time.Duration
}

func (r *realBackend) UpdateWorkflowRetentionPeriod(ctx context.Context, d time.Duration) error {
	svc := r.cli.WorkflowService()

	res, err := svc.DescribeNamespace(ctx, &workflowservice.DescribeNamespaceRequest{Namespace: r.ns})
	if err != nil {
		return err
	}

	if res.GetConfig() == nil {
		res.Config = &namespace.NamespaceConfig{}
	}

	res.Config.WorkflowExecutionRetentionTtl = durationpb.New(d)

	_, err = svc.UpdateNamespace(
		ctx,
		&workflowservice.UpdateNamespaceRequest{
			Namespace: r.ns,
			Config:    res.GetConfig(),
		},
	)

	return err
}
