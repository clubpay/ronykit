package rony

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
)

// freeAddr returns a loopback address with a port that was free a moment
// ago. The gateway does not expose its bound address, so tests that must
// dial a listener reserve a port this way instead of using ":0".
func freeAddr(tb testing.TB) string {
	tb.Helper()

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("reserve port: %v", err)
	}

	addr := ln.Addr().String()
	_ = ln.Close()

	return addr
}

func pingHandler(_ *UnaryCtx[*goodState, goodAction], in goodIn) (*goodOut, error) {
	return &goodOut{OK: in.ID >= 0}, nil
}

func setupPing(srv *Server, opt ...UnaryOption) {
	Setup[*goodState, goodAction](
		srv,
		"bench",
		func() *goodState { return &goodState{} },
		WithUnary[*goodState, goodAction, goodIn, goodOut](
			pingHandler,
			append([]UnaryOption{GET("/ping")}, opt...)...,
		),
	)
}

func benchmarkDefaultListener(b *testing.B, opts ...ServerOption) {
	b.Helper()

	addr := freeAddr(b)
	srv := NewServer(append([]ServerOption{Listen(addr)}, opts...)...)
	setupPing(srv)

	if err := srv.Start(context.Background()); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { srv.Stop(context.Background()) })

	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 1}}
	url := "http://" + addr + "/ping?id=1"

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		res, err := client.Get(url) //nolint:noctx
		if err != nil {
			b.Fatal(err)
		}

		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()

		if res.StatusCode != http.StatusOK {
			b.Fatalf("unexpected status: %d", res.StatusCode)
		}
	}
}

// BenchmarkDefaultListener measures an end-to-end request on the default
// listener over one keep-alive loopback connection, with and without a named
// listener next to it.
func BenchmarkDefaultListener(b *testing.B) {
	b.Run("Single", func(b *testing.B) {
		benchmarkDefaultListener(b)
	})
	b.Run("WithNamedListener", func(b *testing.B) {
		benchmarkDefaultListener(b, WithListener("internal", freeAddr(b)))
	})
}
