package kit

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestContextResetClearsRequestState checks that a context taken back from
// the pool starts clean. Before the fix, reset kept the error, so a new
// request saw HasError true after an earlier request's failed write.
func TestContextResetClearsRequestState(t *testing.T) {
	ls := &localStore{kv: map[string]any{}}
	ctx := newContext(ls)
	conn := newBenchConn()
	ctx.conn = conn
	ctx.in = newEnvelope(ctx, conn, false)

	require.True(t, ctx.Error(errors.New("write to closed connection")))
	ctx.Limited().SetRemoteExecutionTimeout(5 * time.Second)
	ctx.SetStatusCode(http.StatusTeapot)
	ctx.Set("key", "value")

	ctx.reset()

	require.False(t, ctx.HasError(), "the error of the last request is cleared")
	require.Zero(t, ctx.rxt, "the remote execution timeout of the last request is cleared")
	require.Equal(t, http.StatusOK, ctx.GetStatusCode())
	require.Nil(t, ctx.Get("key"))
}

// TestContextPoolReuseStartsWithoutError takes a context from the pool after
// a request that failed and checks that the next request has no error.
func TestContextPoolReuseStartsWithoutError(t *testing.T) {
	pool := &ctxPool{ls: &localStore{kv: map[string]any{}}}

	first := pool.acquireCtx(newBenchConn())
	first.Error(errors.New("write to closed connection"))
	pool.releaseCtx(first)

	next := pool.acquireCtx(newBenchConn())
	require.False(t, next.HasError())
	pool.releaseCtx(next)
}
