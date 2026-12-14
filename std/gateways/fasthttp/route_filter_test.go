package fasthttp

import (
	"testing"

	"github.com/clubpay/ronykit/kit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type filterCall struct {
	svc        string
	contractID string
}

func newFilteredBundle(t *testing.T, opts ...Option) *bundle {
	t.Helper()

	gw, err := New(opts...)
	require.NoError(t, err)

	b := gw.(*bundle) //nolint:forcetypeassert
	b.Subscribe(nopDelegate{})

	return b
}

func serveStatus(b *bundle, method, uri string) int {
	ctx := newRequestCtx(method, uri)
	b.srv.Handler(ctx)

	return ctx.Response.StatusCode()
}

func TestRouteFilter(t *testing.T) {
	var calls []filterCall

	b := newFilteredBundle(t, WithRouteFilter(func(svc, contractID string) bool {
		calls = append(calls, filterCall{svc: svc, contractID: contractID})

		return contractID != "svc.blocked"
	}))

	b.Register("svc", "svc.allowed", kit.JSON, REST("GET", "/allowed"), kit.RawMessage{}, kit.RawMessage{})
	b.Register("svc", "svc.blocked", kit.JSON, REST("GET", "/blocked"), kit.RawMessage{}, kit.RawMessage{})
	b.Register("svc", "svc.allowed", kit.JSON, RPC("allowedRPC"), kit.RawMessage{}, kit.RawMessage{})
	b.Register("svc", "svc.blocked", kit.JSON, RPC("blockedRPC"), kit.RawMessage{}, kit.RawMessage{})

	assert.Equal(t, []filterCall{
		{svc: "svc", contractID: "svc.allowed"},
		{svc: "svc", contractID: "svc.blocked"},
		{svc: "svc", contractID: "svc.allowed"},
		{svc: "svc", contractID: "svc.blocked"},
	}, calls)

	t.Run("REST", func(t *testing.T) {
		assert.Equal(t, 200, serveStatus(b, "GET", "/allowed"))
		assert.Equal(t, 404, serveStatus(b, "GET", "/blocked"))
	})

	t.Run("RPC", func(t *testing.T) {
		assert.Contains(t, b.rpcRoutes, "allowedRPC")
		assert.NotContains(t, b.rpcRoutes, "blockedRPC")
	})

	t.Run("NotCalledPerRequest", func(t *testing.T) {
		before := len(calls)
		for range 10 {
			serveStatus(b, "GET", "/allowed")
			serveStatus(b, "GET", "/blocked")
		}

		assert.Len(t, calls, before)
	})
}

func TestRouteFilterNilRegistersAll(t *testing.T) {
	for name, opts := range map[string][]Option{
		"NoOption":  nil,
		"NilFilter": {WithRouteFilter(nil)},
	} {
		t.Run(name, func(t *testing.T) {
			b := newFilteredBundle(t, opts...)
			b.Register("svc", "svc.1", kit.JSON, REST("GET", "/a"), kit.RawMessage{}, kit.RawMessage{})
			b.Register("svc", "svc.2", kit.JSON, RPC("b"), kit.RawMessage{}, kit.RawMessage{})

			assert.Equal(t, 200, serveStatus(b, "GET", "/a"))
			assert.Contains(t, b.rpcRoutes, "b")
		})
	}
}

func TestRouteFilterLastOptionWins(t *testing.T) {
	b := newFilteredBundle(t,
		WithRouteFilter(func(string, string) bool { return false }),
		WithRouteFilter(func(string, string) bool { return true }),
	)
	b.Register("svc", "svc.1", kit.JSON, REST("GET", "/a"), kit.RawMessage{}, kit.RawMessage{})

	assert.Equal(t, 200, serveStatus(b, "GET", "/a"))
}
