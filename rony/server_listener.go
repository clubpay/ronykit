package rony

import (
	"crypto/tls"
	"fmt"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/desc"
	"github.com/clubpay/ronykit/x/rkit"
)

// DefaultListener is the name of the listener set by Listen. Pass it to
// OnListener, StreamOnListener or RelayOnListener to keep a route on the
// default listener as well as on named listeners. It is reserved and cannot be
// used with WithListener.
const DefaultListener = "default"

type listenerConfig struct {
	name string
	addr string
	tls  *tls.Config
	// secure is set by WithTLSListener, so a nil tls is an error there.
	secure bool
}

// WithListener adds a named listener: one more HTTP gateway on addr. It uses
// the same gateway settings as the default listener (CORS, server name,
// buffer and body sizes, compression, predicate key, websocket endpoint,
// custom RPC, header normalizing) but does not serve the API docs, the
// WithServerFS file systems or the reverse proxy.
//
// A named listener serves only the routes bound to it with OnListener,
// StreamOnListener or RelayOnListener; any other request gets 404. Routes
// without a binding stay on the default listener only.
//
// Use it, for example, to serve internal-only routes on a separate port that a
// network policy can restrict. Start returns an error if name is empty,
// reserved, or used twice, or if addr is empty.
func WithListener(name, addr string) ServerOption {
	return func(cfg *serverConfig) {
		cfg.listeners = append(cfg.listeners, listenerConfig{name: name, addr: addr})
	}
}

// WithTLSListener is WithListener with TLS: the named listener serves only
// HTTPS on addr, with tlsCfg. tlsCfg must give a certificate (Certificates,
// GetCertificate, or GetConfigForClient); use GetCertificate to reload a
// renewed certificate without a restart. Start returns an error if tlsCfg is
// nil or has no certificate.
//
// Use it, for example, for routes that callers reach through a network an
// untrusted process can read, such as a sidecar in a shared pod network.
func WithTLSListener(name, addr string, tlsCfg *tls.Config) ServerOption {
	return func(cfg *serverConfig) {
		cfg.listeners = append(
			cfg.listeners,
			listenerConfig{name: name, addr: addr, tls: tlsCfg, secure: true},
		)
	}
}

// OnListener binds a unary route (WithUnary or WithRawUnary) to the named
// listeners. The route is served only on those listeners; include
// DefaultListener to keep it on the default listener too. A route bound to a
// listener that was not added with WithListener makes Start fail. Calling
// OnListener with no names leaves the route unbound.
func OnListener(names ...string) UnaryOption {
	return func(cfg *unaryConfig) {
		cfg.Listeners = append(cfg.Listeners, names...)
	}
}

// StreamOnListener is OnListener for WithStream routes.
func StreamOnListener(names ...string) StreamOption {
	return func(cfg *streamConfig) {
		cfg.Listeners = append(cfg.Listeners, names...)
	}
}

// RelayOnListener is OnListener for WithRelay routes.
func RelayOnListener(names ...string) RelayOption {
	return func(cfg *relayConfig) {
		cfg.Listeners = append(cfg.Listeners, names...)
	}
}

// listenerBinding records the listeners a contract is bound to. As a
// kit.ContractWrapper it learns the contract ID that kit assigns while
// building the service, and leaves the contract itself unchanged, so it adds
// nothing to the request path.
type listenerBinding struct {
	cfg   *serverConfig
	route string
	names []string
}

var _ kit.ContractWrapper = (*listenerBinding)(nil)

func (lb *listenerBinding) Wrap(c kit.Contract) kit.Contract {
	if lb.cfg.boundContracts != nil {
		lb.cfg.boundContracts[c.ID()] = lb.names
	}

	return c
}

// bindListeners binds contract c of service svc to the given listeners.
func (cfg *serverConfig) bindListeners(svc string, c *desc.Contract, names []string) {
	if len(names) == 0 {
		return
	}

	route := svc

	if len(c.RouteSelectors) > 0 {
		rs := c.RouteSelectors[0]
		route += "/" + rkit.Coalesce(rs.Name, fmt.Sprint(rs.Selector))
	}

	lb := &listenerBinding{
		cfg:   cfg,
		route: route,
		names: append([]string(nil), names...),
	}
	cfg.listenerBindings = append(cfg.listenerBindings, lb)
	c.AddWrapper(lb)
}

func (cfg *serverConfig) validateListeners() error {
	known := make(map[string]struct{}, len(cfg.listeners)+1)
	known[DefaultListener] = struct{}{}

	for _, l := range cfg.listeners {
		switch {
		case l.name == "":
			return fmt.Errorf("rony: listener name must not be empty")
		case l.name == DefaultListener:
			return fmt.Errorf("rony: listener name %q is reserved", DefaultListener)
		case l.addr == "":
			return fmt.Errorf("rony: listener %q has an empty address", l.name)
		case l.secure && !hasCertificate(l.tls):
			return fmt.Errorf("rony: TLS listener %q has no certificate", l.name)
		}

		if _, ok := known[l.name]; ok {
			return fmt.Errorf("rony: duplicate listener %q", l.name)
		}

		known[l.name] = struct{}{}
	}

	for _, lb := range cfg.listenerBindings {
		for _, name := range lb.names {
			if _, ok := known[name]; !ok {
				return fmt.Errorf("rony: route %q is bound to unknown listener %q", lb.route, name)
			}
		}
	}

	return nil
}

func hasCertificate(cfg *tls.Config) bool {
	return cfg != nil &&
		(len(cfg.Certificates) > 0 || cfg.GetCertificate != nil || cfg.GetConfigForClient != nil)
}

func defaultListenerFilter(bound map[string][]string) func(svc, contractID string) bool {
	return func(_, contractID string) bool {
		names, ok := bound[contractID]

		return !ok || rkit.Contains(names, DefaultListener)
	}
}

func namedListenerFilter(bound map[string][]string, name string) func(svc, contractID string) bool {
	return func(_, contractID string) bool {
		return rkit.Contains(bound[contractID], name)
	}
}
