package silverhttp

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"

	"github.com/stretchr/testify/require"
)

func TestClientDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   []Option
		manual bool
	}{
		{"default", nil, false},
		{"gateway", []Option{WithCancelOnDisconnect()}, false},
		{"handler", []Option{WithDisconnectTracking()}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := MustNew(tc.opts...).(*bundle)
			entered := make(chan context.Context, 1)
			release := make(chan struct{})
			defer close(release)
			svc := desc.NewService("test").AddContract(desc.NewContract().
				In(&struct{}{}).Out(&struct{}{}).AddRoute(desc.Route("work", GET("/work"))).
				SetHandler(func(ctx *kit.Context) {
					if tc.manual {
						if err := ctx.CancelWhenClientLeaves(); err != nil {
							t.Error(err)
						}
					}
					request := ctx.Context()
					entered <- request
					select {
					case <-request.Done():
					case <-release:
					}
				})).Build()
			kit.NewServer(kit.WithGateway(b), kit.WithService(svc))
			c := svc.Contracts()[0]
			b.Register(svc.Name(), c.ID(), c.Encoding(), c.RouteSelector(), c.Input(), c.Output())
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			defer ln.Close()
			client, err := net.Dial("tcp4", ln.Addr().String())
			require.NoError(t, err)
			defer client.Close()
			conn, err := b.listener(ln).Accept()
			require.NoError(t, err)
			require.Equal(t, client.LocalAddr().String(), conn.RemoteAddr().String())
			done := make(chan struct{})
			go func() {
				defer close(done)
				b.srv.ServeConn(conn)
			}()
			t.Cleanup(func() {
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Error("handler did not finish")
				}
			})
			_, err = io.WriteString(client, "GET /work HTTP/1.1\r\nHost: localhost\r\n\r\n")
			require.NoError(t, err)
			select {
			case ctx := <-entered:
				require.NoError(t, ctx.Err())
				require.NoError(t, client.Close())
				if tc.opts == nil {
					require.Nil(t, ctx.Done())
					return
				}
				select {
				case <-ctx.Done():
					require.ErrorIs(t, ctx.Err(), context.Canceled)
				case <-time.After(2 * time.Second):
					t.Fatal("handler did not observe disconnect")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("handler did not start")
			}
		})
	}
}
