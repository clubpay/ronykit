package kit

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/stretchr/testify/require"
)

type watchedConn struct {
	*benchConn
	cancel context.CancelFunc
	err    error
}

func (c *watchedConn) WatchDisconnect(cancel context.CancelFunc) (func(), error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.cancel != nil {
		return nil, errors.New("duplicate watch")
	}
	c.cancel = cancel
	return func() { c.cancel = nil }, nil
}

func TestCancelWhenClientLeaves(t *testing.T) {
	p := &ctxPool{}
	conn := &watchedConn{benchConn: newBenchConn()}
	ctx := p.acquireCtx(conn)
	parent, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	ctx.SetUserContext(parent)
	ctx.Set("trace", "abc")
	before := ctx.Context()
	require.NoError(t, ctx.CancelWhenClientLeaves())
	request := ctx.Context()
	require.NoError(t, ctx.CancelWhenClientLeaves())
	require.Same(t, request, ctx.Context())
	require.Equal(t, "abc", request.Value("trace"))
	want, _ := parent.Deadline()
	got, ok := request.Deadline()
	require.True(t, ok)
	require.Equal(t, want, got)
	conn.cancel()
	require.ErrorIs(t, request.Err(), context.Canceled)
	require.NoError(t, before.Err())
	p.releaseCtx(ctx)
	require.Nil(t, conn.cancel)
}

func TestDisconnectWatchCleanup(t *testing.T) {
	p := &ctxPool{}
	conn := &watchedConn{benchConn: newBenchConn()}
	ctx := p.acquireCtx(conn)
	require.NoError(t, ctx.CancelWhenClientLeaves())
	request := ctx.Context()
	ctx.reset()
	require.Nil(t, conn.cancel)
	require.Nil(t, ctx.Context().Done())
	require.NoError(t, request.Err())
	require.NoError(t, ctx.CancelWhenClientLeaves())
	conn.cancel()
	require.NoError(t, request.Err())
}

func TestDisconnectWatchError(t *testing.T) {
	p := &ctxPool{}
	ctx := p.acquireCtx(newBenchConn())
	defer p.releaseCtx(ctx)
	original := ctx.Context()
	require.ErrorIs(t, ctx.CancelWhenClientLeaves(), errors.ErrUnsupported)
	conn := &watchedConn{benchConn: newBenchConn(), err: errors.New("registration failed")}
	ctx.conn = conn
	require.ErrorIs(t, ctx.CancelWhenClientLeaves(), conn.err)
	require.Same(t, original, ctx.Context())
}

func TestCompletedRequestNotRetainedByLiveParent(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &ctxPool{}
	type payload [1024]byte
	finish := func() weak.Pointer[payload] {
		ctx := p.acquireCtx(&watchedConn{benchConn: newBenchConn()})
		defer p.releaseCtx(ctx)
		value := new(payload)
		ctx.SetUserContext(context.WithValue(parent, struct{ tag string }{"req"}, value))
		require.NoError(t, ctx.CancelWhenClientLeaves())
		return weak.Make(value)
	}
	ref := finish()
	require.Eventually(t, func() bool {
		runtime.GC()
		return ref.Value() == nil
	}, 2*time.Second, 10*time.Millisecond, "long-lived parent retained a completed request")
	require.NoError(t, parent.Err())
}

func TestDisconnectParentCancellation(t *testing.T) {
	for _, before := range []bool{false, true} {
		parent, cancel := context.WithCancelCause(t.Context())
		cause := errors.New("service stopped")
		if before {
			cancel(cause)
		}
		p := &ctxPool{}
		ctx := p.acquireCtx(&watchedConn{benchConn: newBenchConn()})
		ctx.SetUserContext(parent)
		require.NoError(t, ctx.CancelWhenClientLeaves())
		request := ctx.Context()
		if before {
			require.ErrorIs(t, request.Err(), context.Canceled)
		}
		cancel(cause)
		p.releaseCtx(ctx)
		select {
		case <-request.Done():
			require.ErrorIs(t, request.Err(), context.Canceled)
			require.ErrorIs(t, context.Cause(request), cause)
		case <-time.After(time.Second):
			t.Fatal("lost parent cancellation on handler return")
		}
	}
}

func TestDisconnectParentDeadline(t *testing.T) {
	cause := errors.New("request timed out")
	parent, cancel := context.WithTimeoutCause(t.Context(), 20*time.Millisecond, cause)
	defer cancel()
	p := &ctxPool{}
	ctx := p.acquireCtx(&watchedConn{benchConn: newBenchConn()})
	defer p.releaseCtx(ctx)
	ctx.SetUserContext(parent)
	require.NoError(t, ctx.CancelWhenClientLeaves())
	child, stop := context.WithCancel(ctx.Context())
	defer stop()
	for _, request := range []context.Context{ctx.Context(), child} {
		select {
		case <-request.Done():
			require.ErrorIs(t, request.Err(), context.DeadlineExceeded)
			require.ErrorIs(t, context.Cause(request), cause)
		case <-time.After(time.Second):
			t.Fatal("deadline was not propagated")
		}
	}
}

func TestDisconnectRacesParentAndPoolReturn(t *testing.T) {
	p := &ctxPool{}
	for range 100 {
		conn := &watchedConn{benchConn: newBenchConn()}
		ctx := p.acquireCtx(conn)
		parent, cancel := context.WithCancel(t.Context())
		ctx.SetUserContext(parent)
		require.NoError(t, ctx.CancelWhenClientLeaves())
		request := ctx.Context()
		// A watcher may already have taken its callback when teardown starts.
		disconnect := conn.cancel
		var wg sync.WaitGroup
		wg.Go(cancel)
		wg.Go(disconnect)
		p.releaseCtx(ctx)
		next := p.acquireCtx(conn)
		require.NoError(t, next.CancelWhenClientLeaves())
		wg.Wait()
		require.ErrorIs(t, request.Err(), context.Canceled)
		require.NoError(t, next.Context().Err())
		p.releaseCtx(next)
	}
}

func TestDisconnectUnsubscribeDoesNotCancel(t *testing.T) {
	p := &ctxPool{}
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := &watchedConn{benchConn: newBenchConn()}
	ctx := p.acquireCtx(conn)
	ctx.SetUserContext(parent)
	require.NoError(t, ctx.CancelWhenClientLeaves())
	request := ctx.Context()
	p.releaseCtx(ctx)
	require.Nil(t, conn.cancel)
	require.NoError(t, request.Err())
	require.NoError(t, parent.Err())
}
