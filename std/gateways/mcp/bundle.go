package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"sync/atomic"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/x/rkit"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cast"
)

type bundle struct {
	srv *mcp.Server
	d   kit.GatewayDelegate

	name         string
	title        string
	version      string
	websiteURL   string
	instructions string

	transport          Transport
	cancelOnDisconnect bool

	addr string
	ln   net.Listener

	httpSrv *http.Server

	serverOpts       mcp.ServerOptions
	streamableOpts   mcp.StreamableHTTPOptions
	sseOpts          mcp.SSEOptions
	stdioTransport   mcp.Transport
	serverConfigFns  []func(*mcp.Server)
	nextConnID       atomic.Uint64
	startedAddr      string
	startedAddrIsSet atomic.Bool
}

var _ kit.Gateway = (*bundle)(nil)

func New(opts ...Option) (kit.Gateway, error) {
	b := &bundle{
		addr:      ":8080",
		transport: TransportStreamableHTTP,
	}

	for _, opt := range opts {
		opt(b)
	}

	switch b.transport {
	case TransportStreamableHTTP, TransportSSE, TransportStdio:
	default:
		return nil, fmt.Errorf("mcp gateway: unknown transport %q", b.transport)
	}

	// Default to an EventStore so stream replay/resumption is supported out of the box.
	// This is memory-backed and bounded by the SDK default (10MiB).
	if b.transport == TransportStreamableHTTP &&
		b.streamableOpts.EventStore == nil && !b.streamableOpts.Stateless {
		b.streamableOpts.EventStore = mcp.NewMemoryEventStore(nil)
	}

	optsCopy := b.serverOpts
	// If user didn't specify Capabilities, we still want default logging capability
	// (the SDK defaults to that when Capabilities is nil).
	optsCopy.Instructions = b.instructions

	b.srv = mcp.NewServer(
		&mcp.Implementation{
			Name:       b.name,
			Title:      b.title,
			Version:    b.version,
			WebsiteURL: b.websiteURL,
		},
		&optsCopy,
	)
	for _, fn := range b.serverConfigFns {
		fn(b.srv)
	}

	return b, nil
}

func MustNew(opts ...Option) kit.Gateway {
	return rkit.Must(New(opts...))
}

func (b *bundle) Start(ctx context.Context, _ kit.GatewayStartConfig) error {
	switch b.transport {
	case TransportStdio:
		return b.startStdio(ctx)
	default:
		return b.startHTTP(ctx)
	}
}

func (b *bundle) startHTTP(ctx context.Context) error {
	if b.httpSrv == nil {
		b.httpSrv = &http.Server{}
	}

	switch b.transport {
	case TransportSSE:
		b.httpSrv.Handler = mcp.NewSSEHandler(
			func(req *http.Request) *mcp.Server { return b.srv },
			&b.sseOpts,
		)
	default:
		b.httpSrv.Handler = mcp.NewStreamableHTTPHandler(
			func(req *http.Request) *mcp.Server { return b.srv },
			&b.streamableOpts,
		)
	}

	if b.ln == nil {
		listenCtx := context.WithoutCancel(ctx)

		ln, err := (&net.ListenConfig{}).Listen(listenCtx, "tcp", b.addr)
		if err != nil {
			return err
		}

		b.ln = ln
	}

	if b.startedAddrIsSet.CompareAndSwap(false, true) {
		b.startedAddr = b.ln.Addr().String()
	}

	go func() {
		// Serve returns http.ErrServerClosed on graceful shutdown.
		err := b.httpSrv.Serve(b.ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			// No logger in kit.Gateway; errors surface via tests/observability.
			_ = err
		}
	}()

	go func() {
		<-ctx.Done()

		_ = b.Shutdown(ctx)
	}()

	return nil
}

func (b *bundle) startStdio(ctx context.Context) error {
	transport := b.stdioTransport
	if transport == nil {
		transport = &mcp.StdioTransport{}
	}

	go func() {
		// Run blocks until the client disconnects or ctx is cancelled.
		err := b.srv.Run(ctx, transport)
		if err != nil && !errors.Is(err, context.Canceled) {
			_ = err
		}
	}()

	go func() {
		<-ctx.Done()

		_ = b.Shutdown(ctx)
	}()

	return nil
}

func (b *bundle) Shutdown(_ context.Context) error {
	if b.httpSrv == nil {
		return nil
	}

	return b.httpSrv.Close()
}

func (b *bundle) Register(
	serviceName, contractID string,
	enc kit.Encoding,
	sel kit.RouteSelector,
	input, output kit.Message,
) {
	inputSchema := rkit.Must(
		jsonschema.ForType(
			reflect.Indirect(reflect.ValueOf(input)).Type(),
			&jsonschema.ForOptions{},
		),
	)

	outputSchema := rkit.Must(
		jsonschema.ForType(
			reflect.Indirect(reflect.ValueOf(output)).Type(),
			&jsonschema.ForOptions{},
		),
	)
	if inputSchema.Type != "object" || outputSchema.Type != "object" {
		return
	}

	inputResolved, err := inputSchema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	if err != nil {
		return
	}

	outputResolved, err := outputSchema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	if err != nil {
		return
	}

	b.srv.AddTool(
		&mcp.Tool{
			Meta: nil,
			Annotations: &mcp.ToolAnnotations{
				DestructiveHint: sel.Query(queryDestructive).(*bool),
				IdempotentHint:  sel.Query(queryIdempotent).(bool),
				OpenWorldHint:   sel.Query(queryOpenWorld).(*bool),
				ReadOnlyHint:    sel.Query(queryReadOnly).(bool),
				Title:           sel.Query(queryTitle).(string),
			},
			Description:  sel.Query(queryDesc).(string),
			InputSchema:  inputSchema,
			Name:         sel.Query(queryName).(string),
			OutputSchema: outputSchema,
			Title:        sel.Query(queryTitle).(string),
		},
		b.getHandler(routeData{
			sel:         sel,
			enc:         enc,
			serviceName: serviceName,
			contractID:  contractID,
			factory:     kit.CreateMessageFactory(input),
			inResolved:  inputResolved,
			outResolved: outputResolved,
		}),
	)
}

type routeData struct {
	sel         kit.RouteSelector
	enc         kit.Encoding
	factory     kit.MessageFactoryFunc
	serviceName string
	contractID  string

	inResolved  *jsonschema.Resolved
	outResolved *jsonschema.Resolved
}

func (b *bundle) getHandler(rd routeData) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Validate and apply defaults to arguments according to the inferred input schema,
		// mirroring the MCP SDK behavior.
		normalizedReq, err := normalizeRequestArgs(req, rd.inResolved)
		if err != nil {
			return nil, err
		}

		req = normalizedReq

		conn := &toolConn{
			call: ctx,
			id:   b.nextConnID.Add(1),
			rd:   rd,
			req:  req,
			res:  &mcp.CallToolResult{},
		}

		b.d.OnOpen(conn)
		defer b.d.OnClose(conn.ConnID())

		b.d.OnMessage(conn, req.Params.Arguments)

		// Ensure we always return a non-nil result shape (avoid null content).
		if conn.res == nil {
			conn.res = &mcp.CallToolResult{Content: []mcp.Content{}}
		} else if conn.res.Content == nil {
			conn.res.Content = []mcp.Content{}
		}

		return conn.res, nil
	}
}

func normalizeRequestArgs(
	req *mcp.CallToolRequest, inResolved *jsonschema.Resolved,
) (*mcp.CallToolRequest, error) {
	if inResolved == nil {
		return req, nil
	}

	v := map[string]any{}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &v); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
	}

	if err := inResolved.ApplyDefaults(&v); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}

	if err := inResolved.Validate(&v); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}

	bb, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal validated args: %w", err)
	}

	req2 := *req
	req2.Params = &mcp.CallToolParamsRaw{
		Meta:      req.Params.Meta,
		Name:      req.Params.Name,
		Arguments: json.RawMessage(bb),
	}

	return &req2, nil
}

func (b *bundle) Subscribe(d kit.GatewayDelegate) {
	b.d = d
}

func (b *bundle) Dispatch(ctx *kit.Context, in []byte) (kit.ExecuteArg, error) {
	conn := ctx.Conn().(*toolConn)

	if b.cancelOnDisconnect {
		if err := ctx.CancelWhenClientLeaves(); err != nil {
			return kit.ExecuteArg{}, err
		}
	}

	m := conn.rd.factory()

	// At this point input has already been validated by getHandler.
	err := kit.UnmarshalMessage(in, m)
	if err != nil {
		return kit.ExecuteArg{}, err
	}

	env := ctx.In().SetMsg(m)
	for k, v := range conn.req.GetParams().GetMeta() {
		env.SetHdr(k, cast.ToString(v))
	}

	conn.res = &mcp.CallToolResult{
		Content:           []mcp.Content{},
		StructuredContent: nil,
		IsError:           false,
	}

	return kit.ExecuteArg{
		ServiceName: conn.rd.serviceName,
		ContractID:  conn.rd.contractID,
		Route:       conn.rd.sel.Query(queryName).(string),
	}, nil
}
