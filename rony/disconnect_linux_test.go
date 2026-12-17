package rony

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"

	"github.com/stretchr/testify/require"
)

func TestClientAbortCancelsDownstream(t *testing.T) {
	for _, mode := range []string{"default", "server", "handler"} {
		t.Run(mode, func(t *testing.T) {
			addr := freeAddr(t)
			type key struct{}
			opts := []ServerOption{Listen(addr), WithGlobalHandlers(func(c *kit.Context) {
				c.SetUserContext(context.WithValue(c.Context(), key{}, "trace"))
			})}
			if mode == "server" {
				opts = append(opts, WithCancelOnDisconnect())
			}
			srv := NewServer(opts...)
			entered := make(chan context.Context, 1)
			release := make(chan struct{})
			Setup(srv, "test", func() *goodState { return &goodState{} },
				WithUnary(func(c *UnaryCtx[*goodState, goodAction], _ goodIn) (*goodOut, error) {
					if mode == "handler" {
						if err := c.CancelWhenClientLeaves(); err != nil {
							t.Error(err)
							return nil, err
						}
					}
					child, cancel := context.WithCancel(c.Context())
					defer cancel()
					entered <- child
					select {
					case <-child.Done():
					case <-release:
					}
					return &goodOut{OK: true}, nil
				}, GET("/work")))
			require.NoError(t, srv.Start(t.Context()))
			defer srv.Stop(t.Context())
			defer close(release)
			ctx, abort := context.WithCancel(t.Context())
			defer abort()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/work?id=1", nil)
			require.NoError(t, err)
			result := make(chan error, 1)
			go func() {
				resp, err := http.DefaultClient.Do(req)
				if resp != nil {
					_ = resp.Body.Close()
				}
				result <- err
			}()
			select {
			case child := <-entered:
				require.Equal(t, "trace", child.Value(key{}))
				require.NoError(t, child.Err())
				abort()
				select {
				case err := <-result:
					require.ErrorIs(t, err, context.Canceled)
				case <-time.After(2 * time.Second):
					t.Fatal("client didn't abort")
				}
				if mode == "default" {
					require.NoError(t, child.Err())
					return
				}
				select {
				case <-child.Done():
					require.ErrorIs(t, child.Err(), context.Canceled)
				case <-time.After(2 * time.Second):
					t.Fatal("child did not observe the abort")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("handler did not start")
			}
		})
	}
}

func BenchmarkDisconnectListener(b *testing.B) {
	b.Run("Disabled", func(b *testing.B) { benchmarkDefaultListener(b) })
	b.Run("Enabled", func(b *testing.B) { benchmarkDefaultListener(b, WithCancelOnDisconnect()) })
}
