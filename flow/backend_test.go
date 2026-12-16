package flow

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/api/namespace/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// fakeFrontend is a plaintext Temporal frontend that records the namespace
// calls it receives and the authorization header sent with each.
type fakeFrontend struct {
	workflowservice.UnimplementedWorkflowServiceServer

	nsExists bool

	mu    sync.Mutex
	calls []string
	auth  []string
	regNS string
	ttl   time.Duration
}

func (f *fakeFrontend) record(ctx context.Context, method string) {
	md, _ := metadata.FromIncomingContext(ctx)

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, method)
	f.auth = append(f.auth, md.Get("authorization")...)
}

func (f *fakeFrontend) snapshot() (calls, auth []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.calls...), append([]string(nil), f.auth...)
}

func (f *fakeFrontend) DescribeNamespace(
	ctx context.Context, req *workflowservice.DescribeNamespaceRequest,
) (*workflowservice.DescribeNamespaceResponse, error) {
	f.record(ctx, "DescribeNamespace")

	if !f.nsExists {
		return nil, serviceerror.NewNamespaceNotFound(req.GetNamespace())
	}

	return &workflowservice.DescribeNamespaceResponse{
		NamespaceInfo: &namespace.NamespaceInfo{Name: req.GetNamespace()},
	}, nil
}

func (f *fakeFrontend) RegisterNamespace(
	ctx context.Context, req *workflowservice.RegisterNamespaceRequest,
) (*workflowservice.RegisterNamespaceResponse, error) {
	f.record(ctx, "RegisterNamespace")

	f.mu.Lock()
	f.regNS = req.GetNamespace()
	f.mu.Unlock()

	return &workflowservice.RegisterNamespaceResponse{}, nil
}

func (f *fakeFrontend) UpdateNamespace(
	ctx context.Context, req *workflowservice.UpdateNamespaceRequest,
) (*workflowservice.UpdateNamespaceResponse, error) {
	f.record(ctx, "UpdateNamespace")

	f.mu.Lock()
	f.ttl = req.GetConfig().GetWorkflowExecutionRetentionTtl().AsDuration()
	f.mu.Unlock()

	return &workflowservice.UpdateNamespaceResponse{}, nil
}

func startFakeFrontend(t *testing.T, f *fakeFrontend) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := grpc.NewServer()
	workflowservice.RegisterWorkflowServiceServer(srv, f)

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(srv.Stop)

	return lis.Addr().String()
}

func apiKeyCreds(key string) Credentials {
	return NewAPIKeyDynamicCredentials(func(context.Context) (string, error) {
		return key, nil
	})
}

func TestNewBackendRegistersNamespaceWithCredentialsOverPlaintext(t *testing.T) {
	f := &fakeFrontend{}
	addr := startFakeFrontend(t, f)

	_, err := NewBackend(BackendConfig{
		HostPort:    addr,
		Namespace:   "agents",
		TaskQueue:   "tq",
		Credentials: apiKeyCreds("token-1"),
		TLSDisabled: true,
	})
	require.NoError(t, err)

	calls, auth := f.snapshot()
	require.Equal(t, []string{"DescribeNamespace", "RegisterNamespace"}, calls)
	require.Equal(t, []string{"Bearer token-1", "Bearer token-1"}, auth)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Equal(t, "agents", f.regNS)
}

func TestNewBackendExistingNamespaceIsNotRegistered(t *testing.T) {
	f := &fakeFrontend{nsExists: true}
	addr := startFakeFrontend(t, f)

	_, err := NewBackend(BackendConfig{HostPort: addr, Namespace: "agents", TaskQueue: "tq"})
	require.NoError(t, err)

	calls, auth := f.snapshot()
	require.Equal(t, []string{"DescribeNamespace"}, calls)
	require.Empty(t, auth)
}

func TestNewBackendSkipNamespaceRegistration(t *testing.T) {
	f := &fakeFrontend{}
	addr := startFakeFrontend(t, f)

	_, err := NewBackend(BackendConfig{
		HostPort:                  addr,
		Namespace:                 "agents",
		TaskQueue:                 "tq",
		Credentials:               apiKeyCreds("token-1"),
		TLSDisabled:               true,
		SkipNamespaceRegistration: true,
	})
	require.NoError(t, err)

	calls, _ := f.snapshot()
	require.Empty(t, calls)
}

func TestNewBackendRejectsSecureWithTLSDisabled(t *testing.T) {
	_, err := NewBackend(BackendConfig{
		HostPort:                  "127.0.0.1:1",
		Namespace:                 "agents",
		TaskQueue:                 "tq",
		Secure:                    true,
		TLSDisabled:               true,
		SkipNamespaceRegistration: true,
	})
	require.Error(t, err)
}

func TestUpdateWorkflowRetentionPeriodUsesCredentials(t *testing.T) {
	f := &fakeFrontend{nsExists: true}
	addr := startFakeFrontend(t, f)

	b, err := NewBackend(BackendConfig{
		HostPort:                  addr,
		Namespace:                 "agents",
		TaskQueue:                 "tq",
		Credentials:               apiKeyCreds("token-2"),
		TLSDisabled:               true,
		SkipNamespaceRegistration: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, b.UpdateWorkflowRetentionPeriod(ctx, 48*time.Hour))

	calls, auth := f.snapshot()
	require.Equal(t, []string{"DescribeNamespace", "UpdateNamespace"}, calls)
	require.Equal(t, []string{"Bearer token-2", "Bearer token-2"}, auth)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Equal(t, 48*time.Hour, f.ttl)
}
