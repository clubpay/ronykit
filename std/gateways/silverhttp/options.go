package silverhttp

import "github.com/clubpay/ronykit/kit"

type Option func(b *bundle)

// WithDisconnectTracking makes CancelWhenClientLeaves available to individual
// handlers without subscribing other requests on this listener.
func WithDisconnectTracking() Option {
	return func(b *bundle) { b.trackDisconnect = true }
}

// WithCancelOnDisconnect enables disconnect cancellation for all requests
// on this listener. Requires Linux TCP sockets.
func WithCancelOnDisconnect() Option {
	return func(b *bundle) {
		b.trackDisconnect = true
		b.cancelOnDisconnect = true
	}
}

func WithServerName(name string) Option {
	return func(b *bundle) {
		b.srvName = name
	}
}

func WithBufferSize(size int64) Option {
	return func(b *bundle) {
		b.srv.MaxBodySize = size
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

func WithCORS(cfg CORSConfig) Option {
	return func(b *bundle) {
		b.cors = newCORS(cfg)
	}
}
