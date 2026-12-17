//go:build linux

package fasthttp

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"

	"github.com/stretchr/testify/require"
)

const getWork = "GET /work HTTP/1.1\r\nHost: localhost\r\n\r\n"

func serveWork(t *testing.T, route kit.RouteSelector, handler kit.HandlerFunc, opts ...Option) net.Conn {
	t.Helper()
	b := MustNew(opts...).(*bundle)
	svc := desc.NewService("test").AddContract(desc.NewContract().
		In(&struct{}{}).Out(&struct{}{}).AddRoute(desc.Route("work", route)).
		SetHandler(handler)).Build()
	kit.NewServer(kit.WithGateway(b), kit.WithService(svc), kit.WithErrorHandler(func(_ *kit.Context, err error) {
		t.Errorf("dispatch: %v", err)
	}))
	c := svc.Contracts()[0]
	b.Register(svc.Name(), c.ID(), c.Encoding(), c.RouteSelector(), c.Input(), c.Output())

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	client, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	server, err := ln.Accept()
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = b.srv.ServeConn(server)
	}()
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("server did not finish")
		}
	})
	return client
}

func TestClientDisconnect(t *testing.T) {
	t.Run("HTTP", func(t *testing.T) { checkClientDisconnect(t, GET("/work")) })
	t.Run("SSE", func(t *testing.T) { checkClientDisconnect(t, SSE("/work")) })
}

func checkClientDisconnect(t *testing.T, route kit.RouteSelector) {
	t.Helper()
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	client := serveWork(t, route, func(ctx *kit.Context) {
		request := ctx.Context()
		entered <- request
		select {
		case <-request.Done():
		case <-release:
		}
	}, WithCancelOnDisconnect())
	_, err := io.WriteString(client, getWork)
	require.NoError(t, err)
	select {
	case request := <-entered:
		require.NoError(t, request.Err())
		require.NoError(t, client.Close())
		select {
		case <-request.Done():
			require.ErrorIs(t, request.Err(), context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("client disconnected but in-flight handler was not canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
}

func TestDisconnectPerHandlerAndPipelining(t *testing.T) {
	entered := make(chan context.Context, 3)
	release := make(chan struct{})
	defer close(release)
	var n int
	client := serveWork(t, GET("/work"), func(ctx *kit.Context) {
		n++
		if n != 2 {
			if err := ctx.CancelWhenClientLeaves(); err != nil {
				t.Error(err)
				return
			}
		}
		request := ctx.Context()
		entered <- request
		if n == 3 {
			select {
			case <-request.Done():
			case <-release:
			}
		}
	})
	next := func() context.Context {
		t.Helper()
		select {
		case c := <-entered:
			return c
		case <-time.After(2 * time.Second):
			t.Fatal("handler did not start")
			return nil
		}
	}
	_, err := io.WriteString(client, getWork+getWork)
	require.NoError(t, err)
	first := next()
	require.NotNil(t, first.Done())
	require.Nil(t, next().Done(), "default path must not inherit a watch")
	require.NoError(t, client.SetReadDeadline(time.Now().Add(2*time.Second)))
	r := bufio.NewReader(client)
	for range 2 {
		resp, err := http.ReadResponse(r, nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.NoError(t, resp.Body.Close())
	}
	_, err = io.WriteString(client, getWork)
	require.NoError(t, err)
	last := next()
	require.NoError(t, last.Err())
	require.NoError(t, client.Close())
	select {
	case <-last.Done():
		require.ErrorIs(t, last.Err(), context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("per-handler opt-in did not observe disconnect")
	}
	require.NoError(t, first.Err(), "a later disconnect must not cancel a completed request")
}
