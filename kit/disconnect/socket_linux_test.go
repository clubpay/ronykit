package disconnect

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func tcpPair(t testing.TB) (*net.TCPConn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	client, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	server, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return client.(*net.TCPConn), server
}

func TestSocketDisconnect(t *testing.T) {
	for _, name := range []string{"FIN", "RST", "closed-before-watch"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, server := tcpPair(t)
			if name == "RST" {
				require.NoError(t, client.SetLinger(0))
			}
			if name == "closed-before-watch" {
				require.NoError(t, client.Close())
			}
			first, firstCancel := context.WithCancel(t.Context())
			defer firstCancel()
			if name != "closed-before-watch" {
				stop, err := WatchSocket(server, firstCancel)
				require.NoError(t, err)
				stop()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop, err := WatchSocket(server, cancel)
			require.NoError(t, err)
			defer stop()
			if name != "closed-before-watch" {
				require.NoError(t, client.Close())
			}
			select {
			case <-ctx.Done():
				require.ErrorIs(t, ctx.Err(), context.Canceled)
			case <-time.After(2 * time.Second):
				t.Fatal("no close event")
			}
			require.NoError(t, first.Err())
		})
	}
}

func TestSocketErrors(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_, err := WatchSocket(a, func() {})
	require.ErrorIs(t, err, errors.ErrUnsupported)
	_, server := tcpPair(t)
	require.NoError(t, server.Close())
	_, err = WatchSocket(server, func() {})
	require.ErrorIs(t, err, net.ErrClosed)
}

func TestSocketWatchesAreIndependent(t *testing.T) {
	const count = 32
	var clients [count]*net.TCPConn
	var requests [count]context.Context
	for i := range count {
		client, server := tcpPair(t)
		request, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		stop, err := WatchSocket(server, cancel)
		require.NoError(t, err)
		t.Cleanup(stop)
		clients[i], requests[i] = client, request
	}
	for i := 0; i < count; i += 2 {
		require.NoError(t, clients[i].Close())
	}
	deadline := time.After(3 * time.Second)
	for i := 0; i < count; i += 2 {
		select {
		case <-requests[i].Done():
			require.ErrorIs(t, requests[i].Err(), context.Canceled)
		case <-deadline:
			t.Fatalf("request %d missed disconnect", i)
		}
	}
	for i := 1; i < count; i += 2 {
		require.NoError(t, requests[i].Err())
	}
}

func BenchmarkSocketWatch(b *testing.B) {
	_, server := tcpPair(b)
	b.ReportAllocs()
	for b.Loop() {
		stop, err := WatchSocket(server, func() {})
		if err != nil {
			b.Fatal(err)
		}
		stop()
	}
}
