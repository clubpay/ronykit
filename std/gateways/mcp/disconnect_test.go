package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCancelToolCall(t *testing.T) {
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	gw := MustNew(WithName("test"), WithTransport(TransportStdio),
		WithStdioTransport(serverTransport), WithCancelOnDisconnect())
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	svc := desc.NewService("svc").AddContract(desc.NewContract().
		In(&sayHiInput{}).Out(&sayHiOutput{}).
		AddRoute(desc.Route("work", Selector{Name: "Work", Title: "Work"})).
		SetHandler(func(ctx *kit.Context) {
			request := ctx.Context()
			entered <- request
			select {
			case <-request.Done():
			case <-release:
			}
		}))
	server := kit.NewServer(kit.WithGateway(gw), kit.WithServiceBuilder(svc))
	server.Start(t.Context())
	defer server.Shutdown(t.Context())
	client := sdk.NewClient(&sdk.Implementation{Name: "client"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	defer close(release)
	call, abort := context.WithCancel(ctx)
	defer abort()
	result := make(chan error, 1)
	go func() {
		_, err := session.CallTool(call, &sdk.CallToolParams{Name: "Work", Arguments: map[string]any{"name": "x", "phone": "1"}})
		result <- err
	}()
	select {
	case req := <-entered:
		if req.Err() != nil {
			t.Fatal("request already canceled")
		}
		abort()
		select {
		case <-req.Done():
			if !errors.Is(req.Err(), context.Canceled) {
				t.Fatal(req.Err())
			}
		case <-ctx.Done():
			t.Fatal("SDK cancellation did not reach the handler")
		}
	case err := <-result:
		t.Fatalf("call ended before handler started: %v", err)
	case <-ctx.Done():
		t.Fatal("handler did not start")
	}
}
