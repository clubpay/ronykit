package fasthttp

import (
	"crypto/tls"
	"fmt"
	"io/fs"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/std/gateways/fasthttp/proxy"
	"github.com/clubpay/ronykit/x/rkit"

	"github.com/valyala/fasthttp"
)

type Option func(b *bundle)

// WithCancelOnDisconnect links in-flight handlers to the peer's disconnect.
// HTTP requires a Linux socket; WebSockets use the connection close event.
func WithCancelOnDisconnect() Option {
	return func(b *bundle) { b.cancelOnDisconnect = true }
}

func SuperFast() Option {
	return func(b *bundle) {
		b.utils = speedUtil()
	}
}

func WithServerName(name string) Option {
	return func(b *bundle) {
		b.srv.Name = name
	}
}

func WithBufferSize(read, write int) Option {
	return func(b *bundle) {
		b.srv.ReadBufferSize = read
		b.srv.WriteBufferSize = write
	}
}

func WithLogger(l kit.Logger) Option {
	return func(b *bundle) {
		b.l = l
	}
}

func Listen(addr string) Option {
	return func(b *bundle) {
		b.listen = addr
	}
}

// WithTLS makes the gateway serve TLS on its listen address. cfg must give a
// certificate: Certificates, GetCertificate, or GetConfigForClient. Use
// GetCertificate to reload a renewed certificate without a restart. Start
// clones cfg, so later changes to it do not affect the running gateway. A
// nil cfg leaves the gateway on plain HTTP.
func WithTLS(cfg *tls.Config) Option {
	return func(b *bundle) {
		b.tlsConfig = cfg
	}
}

func WithCORS(cfg CORSConfig) Option {
	return func(b *bundle) {
		b.cors = newCORS(cfg)
		b.wsUpgrade.CheckOrigin = b.cors.handleWS
	}
}

func WithPredicateKey(key string) Option {
	return func(b *bundle) {
		b.predicateKey = key
	}
}

func WithWebsocketEndpoint(endpoint string) Option {
	return func(b *bundle) {
		b.wsEndpoint = endpoint
	}
}

func WithReverseProxy(path string, opt ...proxy.Option) Option {
	return func(b *bundle) {
		var err error

		b.reverseProxy, err = proxy.NewReverseProxyWith(opt...)
		if err != nil {
			panic(err)
		}

		path = rkit.Coalesce(path, "/")

		b.reverseProxyPath = path
	}
}

func WithCustomRPC(in kit.IncomingRPCFactory, out kit.OutgoingRPCFactory) Option {
	return func(b *bundle) {
		b.rpcInFactory = in
		b.rpcOutFactory = out
	}
}

// WithRouteFilter sets a filter that decides which contracts this gateway serves.
// Register skips a route when filter returns false, so requests for it get 404
// (REST) or kit.ErrNoHandler (RPC). The filter runs once per route at
// registration, never per request. A nil filter, the default, registers every
// route. If the option is given more than once, the last filter wins.
func WithRouteFilter(filter func(svc, contractID string) bool) Option {
	return func(b *bundle) {
		b.routeFilter = filter
	}
}

func WithDisableHeaderNamesNormalizing() Option {
	return func(b *bundle) {
		b.srv.DisableHeaderNamesNormalizing = true
	}
}

func WithServeFS(path string, root string, fs fs.FS) Option {
	return func(b *bundle) {
		b.httpRouter.ServeFilesCustom(
			fmt.Sprintf("%s/{filepath:*}", path),
			&fasthttp.FS{
				FS:         fs,
				Root:       root,
				IndexNames: []string{"index.html", "index.htm"},
			},
		)
	}
}

func WithMaxRequestBodySize(size int) Option {
	return func(b *bundle) {
		b.srv.MaxRequestBodySize = size
	}
}

func WithPoolBufferSize(reqBodyLimit, respBodyLimit int) Option {
	return func(b *bundle) {
		fasthttp.SetBodySizePoolLimit(reqBodyLimit, respBodyLimit)
	}
}

// CompressionLevel is a numeric representation of the compression level
type CompressionLevel int

// Represents compression level that will be used in the middleware
const (
	CompressionLevelDisabled        CompressionLevel = -1
	CompressionLevelDefault         CompressionLevel = 0
	CompressionLevelBestSpeed       CompressionLevel = 1
	CompressionLevelBestCompression CompressionLevel = 2
)

// WithCompressionLevel will enable compressing response body based on the Accept-Encoding header
// of the client request
func WithCompressionLevel(level CompressionLevel) Option {
	return func(b *bundle) {
		b.compress = level
	}
}

// WithAutoDecompressRequests if set TRUE, it automatically decompresses the request body based on the
// Content-Encoding header.
func WithAutoDecompressRequests(t bool) Option {
	return func(b *bundle) {
		b.autoDecompress = t
	}
}

// WithServerConfigOverride allows overriding the default server configuration.
// This is an advanced option that should be used with caution.
func WithServerConfigOverride(fn func(srv *fasthttp.Server)) Option {
	return func(b *bundle) {
		fn(b.srv)
	}
}
