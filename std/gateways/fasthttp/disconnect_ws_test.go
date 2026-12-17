package fasthttp

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"

	"github.com/fasthttp/websocket"
	"github.com/stretchr/testify/require"
)

func TestWebSocketDisconnect(t *testing.T) {
	b := MustNew(WithWebsocketEndpoint("/ws"), WithPredicateKey("p"), WithCancelOnDisconnect()).(*bundle)
	entered := make(chan context.Context, 2)
	release := make(chan struct{})
	defer close(release)
	svc := desc.NewService("test").AddContract(desc.NewContract().
		In(&struct{}{}).Out(&struct{}{}).AddRoute(desc.Route("work", RPC("work"))).
		SetHandler(func(ctx *kit.Context) {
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
	go func() { _ = b.srv.Serve(ln) }()
	defer b.srv.Shutdown()
	client, _, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/ws", nil)
	require.NoError(t, err)
	defer client.Close()
	var requests []context.Context
	for range 2 {
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"id":"1","hdr":{"p":"work"},"payload":{}}`)))
		select {
		case req := <-entered:
			require.NoError(t, req.Err())
			requests = append(requests, req)
		case <-time.After(2 * time.Second):
			t.Fatal("message did not start")
		}
	}
	require.NoError(t, client.Close())
	for _, req := range requests {
		select {
		case <-req.Done():
			require.ErrorIs(t, req.Err(), context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("message did not observe WebSocket close")
		}
	}
}
