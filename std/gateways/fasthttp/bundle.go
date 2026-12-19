package fasthttp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"mime/multipart"
	"net"
	"sync"
	"sync/atomic"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/common"
	"github.com/clubpay/ronykit/kit/errors"
	"github.com/clubpay/ronykit/std/gateways/fasthttp/internal/realip"
	"github.com/clubpay/ronykit/std/gateways/fasthttp/proxy"
	"github.com/clubpay/ronykit/x/p"
	"github.com/clubpay/ronykit/x/rkit"

	"github.com/fasthttp/router"
	"github.com/fasthttp/websocket"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/reuseport"
)

const (
	queryMethod    = "fasthttp.method"
	queryPath      = "fasthttp.path"
	queryDecoder   = "fasthttp.decoder"
	queryPredicate = "fasthttp.predicate"
	queryStream    = "fasthttp.stream"
)

var noExecuteArg = kit.ExecuteArg{}

type bundle struct {
	l      kit.Logger
	d      kit.GatewayDelegate
	srv    *fasthttp.Server
	listen string
	// tlsConfig, when set, serves TLS on listen (WithTLS).
	tlsConfig *tls.Config
	connPool  sync.Pool
	cors      *cors
	utils     util

	reverseProxyPath   string
	reverseProxy       *proxy.ReverseProxy
	httpRouter         *router.Router
	compress           CompressionLevel
	autoDecompress     bool
	cancelOnDisconnect bool

	wsUpgrade     websocket.FastHTTPUpgrader
	rpcRoutes     map[string]*routeData
	wsEndpoint    string
	wsNextID      atomic.Uint64
	predicateKey  string
	rpcInFactory  kit.IncomingRPCFactory
	rpcOutFactory kit.OutgoingRPCFactory
	routeFilter   func(svc, contractID string) bool
}

var _ kit.Gateway = (*bundle)(nil)

func New(opts ...Option) (kit.Gateway, error) {
	r := &bundle{
		httpRouter: router.New(),
		compress:   CompressionLevelDefault,
		rpcRoutes:  map[string]*routeData{},
		srv: &fasthttp.Server{
			MaxRequestBodySize: fasthttp.DefaultMaxRequestBodySize,
		},
		rpcInFactory:  common.SimpleIncomingJSONRPC,
		rpcOutFactory: common.SimpleOutgoingJSONRPC,
		l:             common.NewNopLogger(),
		utils:         defaultUtil(),
	}

	r.wsUpgrade.CheckOrigin = func(ctx *fasthttp.RequestCtx) bool {
		return true
	}
	for _, opt := range opts {
		opt(r)
	}

	r.httpRouter.HandleOPTIONS = true
	r.httpRouter.GlobalOPTIONS = r.cors.handle

	httpHandler := r.httpRouter.Handler
	switch r.compress {
	case CompressionLevelDefault:
		httpHandler = fasthttp.CompressHandlerBrotliLevel(
			r.httpRouter.Handler,
			fasthttp.CompressBrotliDefaultCompression,
			fasthttp.CompressDefaultCompression,
		)
	case CompressionLevelBestSpeed:
		httpHandler = fasthttp.CompressHandlerBrotliLevel(
			r.httpRouter.Handler,
			fasthttp.CompressBrotliBestSpeed,
			fasthttp.CompressBestSpeed,
		)
	case CompressionLevelBestCompression:
		httpHandler = fasthttp.CompressHandlerBrotliLevel(
			r.httpRouter.Handler,
			fasthttp.CompressBrotliBestCompression,
			fasthttp.CompressBestCompression,
		)
	}

	if r.reverseProxy != nil {
		r.httpRouter.ANY(r.reverseProxyPath, r.reverseProxy.ServeHTTP)
	}

	if r.wsEndpoint != "" {
		r.httpRouter.GET(r.wsEndpoint, r.wsHandler)
	}

	r.srv.Handler = httpHandler

	return r, nil
}

func MustNew(opts ...Option) kit.Gateway {
	return rkit.Must(New(opts...))
}

type routeData struct {
	Method      string
	Path        string
	Predicate   string
	ServiceName string
	ContractID  string
	Decoder     DecoderFunc
	Factory     kit.MessageFactoryFunc
	Stream      bool
}

func (b *bundle) Register(
	svcName, contractID string, enc kit.Encoding, sel kit.RouteSelector, input, _ kit.Message,
) {
	if b.routeFilter != nil && !b.routeFilter(svcName, contractID) {
		return
	}

	b.registerRPC(svcName, contractID, enc, sel, input)
	b.registerREST(svcName, contractID, enc, sel, input)
}

func (b *bundle) registerRPC(
	svcName, contractID string, _ kit.Encoding, sel kit.RouteSelector, input kit.Message,
) {
	rpcSelector, ok := sel.(kit.RPCRouteSelector)
	if !ok {
		// this selector is not an RPCRouteSelector then we return with no
		// extra action taken.
		return
	}

	// We don't accept selector with empty Predicate for the obvious reason.
	if rpcSelector.GetPredicate() == "" {
		return
	}

	rd := &routeData{
		ServiceName: svcName,
		ContractID:  contractID,
		Predicate:   rpcSelector.GetPredicate(),
		Factory:     kit.CreateMessageFactory(input),
	}

	b.rpcRoutes[rd.Predicate] = rd
}

func (b *bundle) registerREST(
	svcName, contractID string, enc kit.Encoding, sel kit.RouteSelector, input kit.Message,
) {
	restSelector, ok := sel.(kit.RESTRouteSelector)
	if !ok {
		return
	}

	if restSelector.GetMethod() == "" || restSelector.GetPath() == "" {
		return
	}

	decoder, ok := restSelector.Query(queryDecoder).(DecoderFunc)
	if !ok || decoder == nil {
		decoder = reflectDecoder(enc, kit.CreateMessageFactory(input))
	}

	stream := false
	if ss, ok := restSelector.(kit.StreamRouteSelector); ok {
		stream = ss.IsStream()
	}

	b.httpRouter.Handle(
		restSelector.GetMethod(), restSelector.GetPath(),
		b.genHTTPHandler(
			routeData{
				ServiceName: svcName,
				ContractID:  contractID,
				Method:      restSelector.GetMethod(),
				Path:        restSelector.GetPath(),
				Decoder:     decoder,
				Stream:      stream,
			},
		),
	)
}

func (b *bundle) genHTTPHandler(rd routeData) fasthttp.RequestHandler {
	if rd.Stream {
		return b.genSSEHTTPHandler(rd)
	}

	return func(ctx *fasthttp.RequestCtx) {
		c, ok := b.connPool.Get().(*httpConn)
		if !ok {
			c = &httpConn{}
		}

		c.ctx = ctx
		c.rd = &rd
		b.d.OnOpen(c)

		if b.autoDecompress {
			body, err := c.getBodyUncompressed()
			if err != nil {
				b.l.Errorf("[Gateway][fasthttp] could not uncompress the body: %v", err)
			} else {
				b.d.OnMessage(c, body)
			}
		} else {
			b.d.OnMessage(c, ctx.PostBody())
		}

		b.d.OnClose(c.ConnID())

		c.bb.Reset()
		b.connPool.Put(c)
	}
}

func (b *bundle) genSSEHTTPHandler(rd routeData) fasthttp.RequestHandler {
	return func(ctx *fasthttp.RequestCtx) {
		b.cors.handle(ctx)

		c := &sseHTTPConn{
			httpConn: httpConn{
				ctx: ctx,
				rd:  &rd,
			},
			done: make(chan struct{}),
		}

		setSSEHeaders(ctx)
		ctx.SetStatusCode(fasthttp.StatusOK)

		ctx.SetBodyStreamWriter(func(w *bufio.Writer) {
			defer func() {
				b.d.OnClose(c.ConnID())
			}()

			c.attachWriter(w)
			b.d.OnOpen(c)

			var body []byte

			if b.autoDecompress {
				var err error

				body, err = c.getBodyUncompressed()
				if err != nil {
					b.l.Errorf("[Gateway][fasthttp] could not uncompress the body: %v", err)

					return
				}
			} else {
				body = ctx.PostBody()
			}

			b.d.OnMessage(c, body)
		})
	}
}

func (b *bundle) Dispatch(ctx *kit.Context, in []byte) (kit.ExecuteArg, error) {
	if b.cancelOnDisconnect {
		if err := ctx.CancelWhenClientLeaves(); err != nil {
			b.l.Errorf("[Gateway][fasthttp] cannot watch client disconnect: %v", err)
		}
	}

	switch ctx.Conn().(type) {
	case *httpConn, *sseHTTPConn:
		return b.httpDispatch(ctx, in)
	case *wsConn:
		return b.rpcDispatch(ctx, in)
	default:
		panic("BUG!! incorrect connection")
	}
}

func (b *bundle) wsHandler(ctx *fasthttp.RequestCtx) {
	_ = b.wsUpgrade.Upgrade(
		ctx,
		func(conn *websocket.Conn) {
			wsc := &wsConn{
				kv:            map[string]string{},
				id:            b.wsNextID.Add(1),
				clientIP:      realip.FromRequest(ctx),
				c:             conn,
				rpcOutFactory: b.rpcOutFactory,
			}
			b.d.OnOpen(wsc)

			for {
				_, in, err := conn.ReadMessage()
				if err != nil {
					break
				}

				inBuf := p.FromBytes(in)
				go b.wsHandlerExec(inBuf, wsc)
			}

			wsc.Close()
			b.d.OnClose(wsc.id)
		},
	)
}

func (b *bundle) wsHandlerExec(buf *p.Bytes, wsc *wsConn) {
	b.d.OnMessage(wsc, *buf.Bytes())
	buf.Release()
}

func (b *bundle) rpcDispatch(ctx *kit.Context, in []byte) (kit.ExecuteArg, error) {
	if len(in) == 0 {
		return noExecuteArg, kit.ErrDecodeIncomingContainerFailed
	}

	inputMsgContainer := b.rpcInFactory()

	err := inputMsgContainer.Unmarshal(in)
	if err != nil {
		return noExecuteArg, err
	}

	routeData := b.rpcRoutes[inputMsgContainer.GetHdr(b.predicateKey)]
	if routeData == nil {
		return noExecuteArg, kit.ErrNoHandler
	}

	msg := routeData.Factory()
	switch v := msg.(type) {
	case kit.MultipartFormMessage:
		x := kit.RawMessage{}

		err = inputMsgContainer.ExtractMessage(&x)
		if err != nil {
			return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
		}

		frm, err := multipart.NewReader(
			bytes.NewReader(x),
			rkit.B2S(getMultipartFormBoundary(rkit.S2B(inputMsgContainer.GetHdr("Content-Type")))),
		).ReadForm(int64(b.srv.MaxRequestBodySize))
		if err != nil {
			return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
		}

		v.SetForm(frm)
	case kit.RawMessage:
		err = inputMsgContainer.ExtractMessage(&v)
		msg = v
	default:
		err = inputMsgContainer.ExtractMessage(msg)
	}

	if err != nil {
		return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
	}

	ctx.In().
		SetID(inputMsgContainer.GetID()).
		SetHdrMap(inputMsgContainer.GetHdrMap()).
		SetMsg(msg)

	// release the container
	inputMsgContainer.Release()

	return kit.ExecuteArg{
		ServiceName: routeData.ServiceName,
		ContractID:  routeData.ContractID,
		Route:       routeData.Predicate,
	}, nil
}

func (b *bundle) httpDispatch(ctx *kit.Context, in []byte) (kit.ExecuteArg, error) {
	var conn *httpConn

	switch c := ctx.Conn().(type) {
	case *httpConn:
		conn = c
	case *sseHTTPConn:
		conn = &c.httpConn
	default:
		panic("BUG!! incorrect REST connection")
	}

	// Check CORS rules before even returning errRouteNotFound.
	// This makes sure that we handle any CORS even for non-routable requests.
	b.cors.handle(conn.ctx)

	if conn.rd == nil {
		if conn.ctx.IsOptions() {
			return noExecuteArg, kit.ErrPreflight
		}

		return noExecuteArg, kit.ErrNoHandler
	}

	m, err := conn.rd.Decoder(conn.ctx, in)
	if err != nil {
		return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
	}

	ctx.In().
		SetHdrWalker(conn).
		SetMsg(m)

	return kit.ExecuteArg{
		ServiceName: conn.rd.ServiceName,
		ContractID:  conn.rd.ContractID,
		Route:       fmt.Sprintf("%s %s", conn.rd.Method, conn.rd.Path),
	}, nil
}

func (b *bundle) Start(ctx context.Context, cfg kit.GatewayStartConfig) error {
	var (
		ln  net.Listener
		err error
	)
	if cfg.ReusePort {
		ln, err = reuseport.Listen("tcp4", b.listen)
	} else {
		ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp4", b.listen)
	}

	if err != nil {
		return err
	}

	if b.tlsConfig != nil {
		if !hasCertificate(b.tlsConfig) {
			_ = ln.Close()

			return ErrTLSNoCertificate
		}

		ln = tls.NewListener(ln, b.tlsConfig.Clone())
	}

	go func() {
		err = b.srv.Serve(ln)
		if err != nil {
			b.l.Errorf("[Gateway][fasthttp] got error on serving: %v", err)
			panic(err)
		}
	}()

	return nil
}

// ErrTLSNoCertificate is returned by Start when WithTLS has a config with no
// way to get a certificate.
var ErrTLSNoCertificate = errors.New("fasthttp: TLS config has no certificate")

func hasCertificate(cfg *tls.Config) bool {
	return len(cfg.Certificates) > 0 || cfg.GetCertificate != nil || cfg.GetConfigForClient != nil
}

func (b *bundle) Shutdown(_ context.Context) error {
	return b.srv.Shutdown()
}

func (b *bundle) Subscribe(d kit.GatewayDelegate) {
	b.d = d
}

var (
	strMultipartFormData = []byte("multipart/form-data")
	strBoundary          = []byte("boundary")
)

//nolint:cyclop
func getMultipartFormBoundary(contentType []byte) []byte {
	b := contentType
	if !bytes.HasPrefix(b, strMultipartFormData) {
		return nil
	}

	b = b[len(strMultipartFormData):]
	if len(b) == 0 || b[0] != ';' {
		return nil
	}

	var n int
	for len(b) > 0 {
		n++
		for len(b) > n && b[n] == ' ' {
			n++
		}

		b = b[n:]
		if !bytes.HasPrefix(b, strBoundary) {
			if n = bytes.IndexByte(b, ';'); n < 0 {
				return nil
			}

			continue
		}

		b = b[len(strBoundary):]
		if len(b) == 0 || b[0] != '=' {
			return nil
		}

		b = b[1:]
		if n = bytes.IndexByte(b, ';'); n >= 0 {
			b = b[:n]
		}

		if len(b) > 1 && b[0] == '"' && b[len(b)-1] == '"' {
			b = b[1 : len(b)-1]
		}

		return b
	}

	return nil
}
