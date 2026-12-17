package fastws

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"

	"github.com/panjf2000/gnet/v2"
)

type closingConn struct{ gnet.Conn }

func (closingConn) Context() any { return uint64(1) }
func (closingConn) Close() error { return nil }

func TestDisconnectWhileHandlingMessage(t *testing.T) {
	b := MustNew(WithCancelOnDisconnect()).(*bundle)
	gw := b.eh.(*gateway)
	conn := &wsConn{id: 1}
	gw.conns[1] = conn
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	svc := desc.NewService("test").AddContract(desc.NewContract().
		In(&simpleMsg{}).Out(&simpleMsg{}).AddRoute(desc.Route("work", RPC("work"))).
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
	go b.d.OnMessage(conn, []byte(`{"id":"1","hdr":{"predicate":"work"},"payload":{}}`))
	select {
	case req := <-entered:
		if req.Err() != nil {
			t.Fatal("canceled before close")
		}
		gw.OnClose(closingConn{}, nil)
		if !errors.Is(req.Err(), context.Canceled) {
			t.Fatal("OnClose did not cancel the message")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message did not start")
	}
}
