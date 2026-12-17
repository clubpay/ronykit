package kit

import (
	"context"
	"errors"
	"testing"
	"time"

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
