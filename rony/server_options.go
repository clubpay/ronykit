package rony

import (
	"io/fs"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"
	"github.com/clubpay/ronykit/std/gateways/fasthttp"
	"github.com/clubpay/ronykit/std/gateways/fasthttp/proxy"
)

type docUI string

const (
	swaggerUI docUI = "swagger"
	redocUI   docUI = "redoc"
	scalarUI  docUI = "scalar"
)

type serverConfig struct {
	serverName string
	version    string
	services   map[string]*desc.Service
	edgeOpts   []kit.Option
	// gatewayOpts apply to the default gateway and to every named listener.
	gatewayOpts []fasthttp.Option
	// defaultGatewayOpts apply to the default gateway only: its address,
	// served file systems and the reverse proxy.
	defaultGatewayOpts []fasthttp.Option

	listeners        []listenerConfig
	listenerBindings []*listenerBinding
	// boundContracts maps a contract ID to the listeners it is bound to.
	// See gateways for its lifecycle.
	boundContracts map[string][]string

	serveDocsPath string
	serveDocsUI   docUI
}

func defaultServerConfig() serverConfig {
	return serverConfig{
		gatewayOpts: []fasthttp.Option{
			fasthttp.WithPredicateKey("cmd"),
		},
	}
}

func (cfg *serverConfig) getService(name string) *desc.Service {
	if cfg.services == nil {
		cfg.services = make(map[string]*desc.Service)
	}

	svc, ok := cfg.services[name]
	if !ok {
		svc = desc.NewService(name)
		cfg.services[name] = svc
	}

	return svc
}

func (cfg *serverConfig) allServiceBuilders() []kit.ServiceBuilder {
	svcs := make([]kit.ServiceBuilder, 0, len(cfg.services))
	for _, svc := range cfg.services {
		svcs = append(svcs, svc)
	}

	return svcs
}

func (cfg *serverConfig) allServiceDesc() []desc.ServiceDesc {
	svcs := make([]desc.ServiceDesc, 0, len(cfg.services))

	for idx := range cfg.services {
		svcs = append(svcs, desc.ServiceDescFunc(func() *desc.Service { return cfg.services[idx] }))
	}

	return svcs
}

func (cfg *serverConfig) Gateways() []kit.Gateway {
	return cfg.gateways()
}

func (cfg *serverConfig) gateways(extra ...fasthttp.Option) []kit.Gateway {
	// Contract IDs are known only once kit builds the services, which happens
	// after the gateways are created. listenerBinding.Wrap fills this table
	// during that build, and the route filters read it when the edge server
	// registers the routes. A fresh table per call keeps Start/Stop/Start clean.
	bound := map[string][]string{}
	cfg.boundContracts = bound

	opts := make([]fasthttp.Option, 0, len(cfg.gatewayOpts)+len(cfg.defaultGatewayOpts)+len(extra)+1)
	opts = append(opts, cfg.gatewayOpts...)
	opts = append(opts, cfg.defaultGatewayOpts...)
	opts = append(opts, extra...)

	if len(cfg.listeners) == 0 {
		return []kit.Gateway{fasthttp.MustNew(opts...)}
	}

	opts = append(opts, fasthttp.WithRouteFilter(defaultListenerFilter(bound)))
	gws := make([]kit.Gateway, 0, 1+len(cfg.listeners))
	gws = append(gws, fasthttp.MustNew(opts...))

	for _, l := range cfg.listeners {
		lOpts := make([]fasthttp.Option, 0, len(cfg.gatewayOpts)+3)
		lOpts = append(lOpts, cfg.gatewayOpts...)
		lOpts = append(lOpts,
			fasthttp.Listen(l.addr),
			fasthttp.WithRouteFilter(namedListenerFilter(bound, l.name)),
		)

		if l.tls != nil {
			lOpts = append(lOpts, fasthttp.WithTLS(l.tls))
		}

		gws = append(gws, fasthttp.MustNew(lOpts...))
	}

	return gws
}

type ServerOption func(cfg *serverConfig)

type (
	CORSConfig = fasthttp.CORSConfig
)

func WithCORS(cors CORSConfig) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithCORS(cors))
	}
}

// Listen sets the address of the default listener.
func Listen(addr string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.defaultGatewayOpts = append(cfg.defaultGatewayOpts, fasthttp.Listen(addr))
	}
}

func WithServerName(name string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.serverName = name
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithServerName(name))
	}
}

func WithVersion(version string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.version = version
	}
}

type CompressionLevel = fasthttp.CompressionLevel

// Represents compression level that will be used in the middleware
const (
	CompressionLevelDisabled        CompressionLevel = -1
	CompressionLevelDefault         CompressionLevel = 0
	CompressionLevelBestSpeed       CompressionLevel = 1
	CompressionLevelBestCompression CompressionLevel = 2
)

func WithCompression(lvl CompressionLevel) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithCompressionLevel(lvl))
	}
}

func WithPredicateKey(key string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithPredicateKey(key))
	}
}

func WithWebsocketEndpoint(endpoint string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithWebsocketEndpoint(endpoint))
	}
}

// WithCancelOnDisconnect enables disconnect cancellation on all listeners.
// For individual requests, use BaseCtx.CancelWhenClientLeaves instead.
func WithCancelOnDisconnect() ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithCancelOnDisconnect())
	}
}

// WithReverseProxy serves a reverse proxy on the default listener.
func WithReverseProxy(path string, opt ...proxy.Option) ServerOption {
	return func(cfg *serverConfig) {
		cfg.defaultGatewayOpts = append(cfg.defaultGatewayOpts, fasthttp.WithReverseProxy(path, opt...))
	}
}

func WithCustomRPC(in kit.IncomingRPCFactory, out kit.OutgoingRPCFactory) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithCustomRPC(in, out))
	}
}

func WithTracer(tracer kit.Tracer) ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithTrace(tracer))
	}
}

func WithLogger(logger kit.Logger) ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithLogger(logger))
	}
}

func WithPrefork() ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithPrefork())
	}
}

func WithShutdownTimeout(timeout time.Duration) ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithShutdownTimeout(timeout))
	}
}

func WithGlobalHandlers(handlers ...kit.HandlerFunc) ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithGlobalHandlers(handlers...))
	}
}

func WithDisableHeaderNamesNormalizing() ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithDisableHeaderNamesNormalizing())
	}
}

func WithAPIDocs(path string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.serveDocsPath = path
	}
}

func UseSwaggerUI() ServerOption {
	return func(cfg *serverConfig) {
		cfg.serveDocsUI = swaggerUI
	}
}

func UseRedocUI() ServerOption {
	return func(cfg *serverConfig) {
		cfg.serveDocsUI = redocUI
	}
}

func UseScalarUI() ServerOption {
	return func(cfg *serverConfig) {
		cfg.serveDocsUI = scalarUI
	}
}

// WithServerFS serves fs under path on the default listener.
func WithServerFS(path, root string, fs fs.FS) ServerOption {
	return func(cfg *serverConfig) {
		cfg.defaultGatewayOpts = append(cfg.defaultGatewayOpts, fasthttp.WithServeFS(path, root, fs))
	}
}

func WithErrorHandler(handler kit.ErrHandlerFunc) ServerOption {
	return func(cfg *serverConfig) {
		cfg.edgeOpts = append(cfg.edgeOpts, kit.WithErrorHandler(handler))
	}
}

func WithBufferSize(read, write int) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithBufferSize(read, write))
	}
}

func WithMaxRequestBodySize(size int) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithMaxRequestBodySize(size))
	}
}

func WithPoolBufferSize(reqBody, resBody int) ServerOption {
	return func(cfg *serverConfig) {
		cfg.gatewayOpts = append(cfg.gatewayOpts, fasthttp.WithPoolBufferSize(reqBody, resBody))
	}
}
