package rony

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func listenerTestHandler(_ *UnaryCtx[*goodState, goodAction], _ goodIn) (*goodOut, error) {
	return &goodOut{OK: true}, nil
}

func listenerTestRawHandler(_ *UnaryCtx[*goodState, goodAction], _ goodIn) (kit.RawMessage, error) {
	return kit.RawMessage(`{"ok":true}`), nil
}

func listenerTestStream(_ *StreamCtx[*goodState, goodAction, goodOut], _ goodIn) error {
	return nil
}

func setupListenerRoutes(srv *Server, upstreamURL string, withStream bool) {
	streamOpts := []SetupOption[*goodState, goodAction]{}
	if withStream {
		streamOpts = append(streamOpts, WithStream[*goodState, goodAction, goodIn, goodOut](
			listenerTestStream,
			SSE("/internal-sse"),
			StreamOnListener("internal"),
		))
	}

	Setup[*goodState, goodAction](
		srv,
		"routes",
		func() *goodState { return &goodState{} },
		SetupOptionGroup(streamOpts...),
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			listenerTestHandler,
			GET("/public", UnaryName("public")),
		),
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			listenerTestHandler,
			GET("/internal", UnaryName("internal")),
			POST("/internal", UnaryName("internalPost")),
			OnListener("internal"),
		),
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			listenerTestHandler,
			GET("/both", UnaryName("both")),
			OnListener(DefaultListener, "internal"),
		),
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			listenerTestHandler,
			GET("/admin", UnaryName("admin")),
			OnListener("admin"),
		),
		WithRawUnary[*goodState, goodAction, goodIn](
			listenerTestRawHandler,
			GET("/internal-raw", UnaryName("internalRaw")),
			OnListener("internal"),
		),
	)

	Setup[EMPTY, NOP](
		srv,
		"relay",
		EmptyState(),
		WithRelay(
			func(ctx *SRelayCtx) error {
				return ctx.Relay(upstreamURL, kit.RelayConfig{})
			},
			RelayGET("/internal-relay"),
			RelayOnListener("internal"),
		),
	)
}

func httpStatus(t *testing.T, method, url string) int {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	require.NoError(t, err)

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	res, err := client.Do(req)
	require.NoError(t, err)

	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()

	return res.StatusCode
}

func newListenerTestServer(t *testing.T, withStream bool, opts ...ServerOption) (srv *Server, mainAddr, internalAddr, adminAddr string) {
	t.Helper()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	mainAddr, internalAddr, adminAddr = freeAddr(t), freeAddr(t), freeAddr(t)
	srv = NewServer(append(
		[]ServerOption{
			Listen(mainAddr),
			WithListener("internal", internalAddr),
			WithListener("admin", adminAddr),
		},
		opts...,
	)...)
	setupListenerRoutes(srv, upstream.URL, withStream)

	return srv, mainAddr, internalAddr, adminAddr
}

func assertListenerRouting(t *testing.T, withStream bool, mainAddr, internalAddr, adminAddr string) {
	t.Helper()

	cases := []struct {
		method   string
		path     string
		main     int
		internal int
		admin    int
	}{
		{method: http.MethodGet, path: "/public", main: 200, internal: 404, admin: 404},
		{method: http.MethodGet, path: "/internal", main: 404, internal: 200, admin: 404},
		{method: http.MethodPost, path: "/internal", main: 404, internal: 200, admin: 404},
		{method: http.MethodGet, path: "/both", main: 200, internal: 200, admin: 404},
		{method: http.MethodGet, path: "/admin", main: 404, internal: 404, admin: 200},
		{method: http.MethodGet, path: "/internal-raw", main: 404, internal: 200, admin: 404},
		{method: http.MethodGet, path: "/internal-sse", main: 404, internal: 200, admin: 404},
		{method: http.MethodGet, path: "/internal-relay", main: 404, internal: 200, admin: 404},
	}

	for _, tc := range cases {
		if !withStream && tc.path == "/internal-sse" {
			continue
		}

		assert.Equal(t, tc.main, httpStatus(t, tc.method, "http://"+mainAddr+tc.path), "main %s %s", tc.method, tc.path)
		assert.Equal(t, tc.internal, httpStatus(t, tc.method, "http://"+internalAddr+tc.path), "internal %s %s", tc.method, tc.path)
		assert.Equal(t, tc.admin, httpStatus(t, tc.method, "http://"+adminAddr+tc.path), "admin %s %s", tc.method, tc.path)
	}
}

func TestNamedListenerRouting(t *testing.T) {
	srv, mainAddr, internalAddr, adminAddr := newListenerTestServer(t, true)

	require.NoError(t, srv.Start(context.Background()))
	t.Cleanup(func() { srv.Stop(context.Background()) })

	assertListenerRouting(t, true, mainAddr, internalAddr, adminAddr)
}

// Stream routes are left out: a stream contract has a fixed name, and
// desc.Service.Build rejects that name on a second build, so restarting a
// server with stream routes fails independently of listeners.
func TestNamedListenerStartStopStart(t *testing.T) {
	srv, mainAddr, internalAddr, adminAddr := newListenerTestServer(t, false,
		WithAPIDocs("/docs"),
		WithServerFS("/static", ".", fstest.MapFS{"index.html": {Data: []byte("ok")}}),
	)

	gatewayOpts := len(srv.cfg.gatewayOpts)
	defaultOnlyOpts := len(srv.cfg.defaultGatewayOpts)
	listeners := len(srv.cfg.listeners)
	bindings := len(srv.cfg.listenerBindings)

	for range 3 {
		require.NoError(t, srv.Start(context.Background()))
		assertListenerRouting(t, false, mainAddr, internalAddr, adminAddr)
		srv.Stop(context.Background())

		assert.Len(t, srv.cfg.gatewayOpts, gatewayOpts)
		assert.Len(t, srv.cfg.defaultGatewayOpts, defaultOnlyOpts)
		assert.Len(t, srv.cfg.listeners, listeners)
		assert.Len(t, srv.cfg.listenerBindings, bindings)
		assert.Len(t, srv.cfg.gateways(), 1+listeners)
	}
}

func TestNamedListenerSkipsDocsAndServeFS(t *testing.T) {
	srv, mainAddr, internalAddr, _ := newListenerTestServer(t, true,
		WithAPIDocs("/docs"),
		WithServerFS("/static", ".", fstest.MapFS{"index.html": {Data: []byte("ok")}}),
	)

	require.NoError(t, srv.Start(context.Background()))
	t.Cleanup(func() { srv.Stop(context.Background()) })

	assert.Equal(t, 200, httpStatus(t, http.MethodGet, "http://"+mainAddr+"/docs/"))
	assert.Equal(t, 200, httpStatus(t, http.MethodGet, "http://"+mainAddr+"/static/index.html"))
	assert.Equal(t, 404, httpStatus(t, http.MethodGet, "http://"+internalAddr+"/docs/"))
	assert.Equal(t, 404, httpStatus(t, http.MethodGet, "http://"+internalAddr+"/static/index.html"))
}

func TestNamedListenerSharesGatewayOptions(t *testing.T) {
	srv, mainAddr, internalAddr, _ := newListenerTestServer(t, true,
		WithServerName("shared-name"),
		WithMaxRequestBodySize(16),
	)

	require.NoError(t, srv.Start(context.Background()))
	t.Cleanup(func() { srv.Stop(context.Background()) })

	for _, url := range []string{"http://" + mainAddr + "/both", "http://" + internalAddr + "/both"} {
		res, err := http.Get(url) //nolint:noctx
		require.NoError(t, err)
		_ = res.Body.Close()
		assert.Equal(t, "shared-name", res.Header.Get("Server"), url)
	}
}

func TestListenerBindingErrors(t *testing.T) {
	cases := []struct {
		name    string
		opts    []ServerOption
		bind    []string
		wantErr string
	}{
		{
			name:    "UnknownListener",
			bind:    []string{"internal", "missing"},
			opts:    []ServerOption{WithListener("internal", "127.0.0.1:0")},
			wantErr: `route "svc/bound" is bound to unknown listener "missing"`,
		},
		{
			name:    "UnknownListenerWithoutAnyListener",
			bind:    []string{"internal"},
			wantErr: `route "svc/bound" is bound to unknown listener "internal"`,
		},
		{
			name:    "EmptyListenerNameInBinding",
			bind:    []string{""},
			wantErr: `route "svc/bound" is bound to unknown listener ""`,
		},
		{
			name:    "EmptyName",
			opts:    []ServerOption{WithListener("", "127.0.0.1:0")},
			wantErr: "listener name must not be empty",
		},
		{
			name:    "ReservedName",
			opts:    []ServerOption{WithListener(DefaultListener, "127.0.0.1:0")},
			wantErr: `listener name "default" is reserved`,
		},
		{
			name: "DuplicateName",
			opts: []ServerOption{
				WithListener("internal", "127.0.0.1:0"),
				WithListener("internal", "127.0.0.1:0"),
			},
			wantErr: `duplicate listener "internal"`,
		},
		{
			name:    "EmptyAddr",
			opts:    []ServerOption{WithListener("internal", "")},
			wantErr: `listener "internal" has an empty address`,
		},
		{
			name:    "TLSWithNilConfig",
			opts:    []ServerOption{WithTLSListener("internal", "127.0.0.1:0", nil)},
			wantErr: `TLS listener "internal" has no certificate`,
		},
		{
			name:    "TLSWithoutCertificate",
			opts:    []ServerOption{WithTLSListener("internal", "127.0.0.1:0", &tls.Config{})},
			wantErr: `TLS listener "internal" has no certificate`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(append([]ServerOption{Listen("127.0.0.1:0")}, tc.opts...)...)

			unaryOpts := []UnaryOption{GET("/bound", UnaryName("bound"))}
			if tc.bind != nil {
				unaryOpts = append(unaryOpts, OnListener(tc.bind...))
			}

			Setup[*goodState, goodAction](
				srv,
				"svc",
				func() *goodState { return &goodState{} },
				WithUnary[*goodState, goodAction, goodIn, goodOut](listenerTestHandler, unaryOpts...),
			)

			err := srv.Start(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)

			// Start failed before any gateway was created, so Stop is a no-op.
			assert.Nil(t, srv.edge)
			srv.Stop(context.Background())
		})
	}
}

func TestListenerOptionsWithoutNames(t *testing.T) {
	srv := NewServer(Listen("127.0.0.1:0"))

	Setup[*goodState, goodAction](
		srv,
		"svc",
		func() *goodState { return &goodState{} },
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			listenerTestHandler,
			GET("/a"),
			OnListener(),
		),
		WithStream[*goodState, goodAction, goodIn, goodOut](
			listenerTestStream,
			RPC("b"),
			StreamOnListener(),
		),
	)

	assert.Empty(t, srv.cfg.listenerBindings)
	require.NoError(t, srv.initEdge())
}

func TestNoListenersKeepsSingleGateway(t *testing.T) {
	cfg := defaultServerConfig()
	Listen("127.0.0.1:0")(&cfg)

	assert.Len(t, cfg.gateways(), 1)
	assert.Len(t, cfg.Gateways(), 1)

	WithListener("internal", "127.0.0.1:0")(&cfg)
	assert.Len(t, cfg.gateways(), 2)
}
