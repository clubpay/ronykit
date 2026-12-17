package disconnect

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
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

func TestPollerRecoversAfterWaitFailure(t *testing.T) {
	p := &poller{fd: -1, wait: unix.EpollWait}
	p.run() // epoll_wait(-1) returns EBADF with no active watches.
	creates := 0
	p.create = func(flags int) (int, error) {
		creates++
		if creates == 1 || creates == 3 {
			return -1, unix.EMFILE // one failure at startup and another during recovery
		}
		return unix.EpollCreate1(flags)
	}
	// Exercise interruptions, a failed waiter with a live subscription, and
	// finally a failed idle waiter. Use real epoll for the disconnect itself.
	calls := 0
	restored := make(chan int, 1)
	p.wait = func(fd int, events []unix.EpollEvent, _ int) (int, error) {
		calls++
		switch calls {
		case 1:
			return -1, unix.EINTR
		case 2:
			return -1, unix.EIO
		case 3:
			restored <- creates
			// A runtime signal can interrupt the real wait too. Do not
			// advance the injected sequence until an event arrives.
			for {
				n, err := unix.EpollWait(fd, events, 2000)
				if !errors.Is(err, unix.EINTR) {
					return n, err
				}
			}
		default:
			return -1, unix.EIO
		}
	}
	client, server := tcpPair(t)
	raw, err := server.(syscall.Conn).SyscallConn()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = p.watch(raw, cancel)
	require.ErrorIs(t, err, unix.EMFILE)
	stop, err := p.watch(raw, cancel)
	require.NoError(t, err)
	defer stop()
	select {
	case attempts := <-restored:
		require.Equal(t, 4, attempts)
	case <-time.After(time.Second):
		t.Fatal("waiter did not recover")
	}
	require.NoError(t, ctx.Err())
	require.NoError(t, client.Close())
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("next watch registered without a working event loop")
	}
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.fd < 0 && len(p.active) == 0
	}, time.Second, time.Millisecond)
}

func TestPollerCleanupDuringRecovery(t *testing.T) {
	_, server := tcpPair(t)
	raw, err := server.(syscall.Conn).SyscallConn()
	require.NoError(t, err)
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	// An exhausted fd table must not block the last handler's cleanup.
	retrying := make(chan struct{}, 1)
	p := &poller{
		fd:     -1,
		active: map[uint64]watch{1: {socket: raw, cancel: cancel}},
		create: func(int) (int, error) {
			select {
			case retrying <- struct{}{}:
			default:
			}
			return -1, unix.EMFILE
		},
	}
	finished := make(chan bool, 1)
	go func() { finished <- p.recoverWait(unix.EBADF) }()
	select {
	case <-retrying:
	case <-time.After(time.Second):
		t.Fatal("recovery never ran")
	}
	_, err = p.watch(raw, cancel)
	require.ErrorIs(t, err, unix.EAGAIN)
	p.stop(1)
	select {
	case recovered := <-finished:
		require.False(t, recovered)
		require.Nil(t, p.active)
		require.NoError(t, parent.Err())
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not stop after last unsubscribe")
	}
}
