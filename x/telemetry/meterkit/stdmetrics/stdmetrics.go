// Package stdmetrics defines the metrics that every service should have, so
// that one dashboard works for all of them: inbound and outbound HTTP
// requests, connection pools, panics, and build information.
//
// The HTTP names follow the OpenTelemetry semantic conventions. The other
// names take the prefix of the application:
//
//	std := stdmetrics.New(metrics.Catalog, "app_")
//	std.Server.Observe(ctx, route, method, status, elapsed)
package stdmetrics

import (
	"context"
	"strings"
	"time"

	"github.com/clubpay/ronykit/x/telemetry/meterkit"
)

// Owner is the owner recorded in the standard definitions.
const Owner = "runner"

// Standard are the standard instruments of one service.
type Standard struct {
	Server HTTPServer
	Client HTTPClient
	// Panics counts recovered panics by where they happened.
	Panics *meterkit.Counter

	set    *meterkit.Set
	prefix string
}

// Options change the bounds of the standard labels.
type Options struct {
	// MaxRoutes bounds the http_route label. Default 300.
	MaxRoutes int
	// MaxPeers bounds the peer_service label. Default 30.
	MaxPeers int
}

var (
	methodLabel = meterkit.Label{
		Key:    "http_request_method",
		Values: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
		Doc:    "HTTP method. Other methods are recorded as other.",
	}
	statusLabel = meterkit.Label{
		Key:    "http_response_status_class",
		Values: []string{"1xx", "2xx", "3xx", "4xx", "5xx"},
		Doc:    "Class of the response status code.",
	}
)

// New adds the standard definitions to the Set. prefix is the application
// prefix of the names that no public convention covers, for example "app_".
func New(set *meterkit.Set, prefix string, opt ...Options) *Standard {
	o := Options{MaxRoutes: 300, MaxPeers: 30}
	if len(opt) > 0 {
		if opt[0].MaxRoutes > 0 {
			o.MaxRoutes = opt[0].MaxRoutes
		}

		if opt[0].MaxPeers > 0 {
			o.MaxPeers = opt[0].MaxPeers
		}
	}

	route := meterkit.Label{
		Key: "http_route", Max: o.MaxRoutes,
		Doc: "Registered route pattern, never the raw path.",
	}
	peer := meterkit.Label{
		Key: "peer_service", Max: o.MaxPeers,
		Doc: "Logical name of the called service, never a host name with an id.",
	}
	routeNote := "Bounded by the number of registered routes."

	return &Standard{
		set:    set,
		prefix: prefix,
		Server: HTTPServer{
			duration: set.Histogram(meterkit.Def{
				Name:             "http_server_request_duration",
				Unit:             meterkit.Seconds,
				Desc:             "Time to serve an inbound request, by route, method, and status class. Its count is the request rate.",
				Labels:           []meterkit.Label{route, methodLabel, statusLabel},
				Buckets:          meterkit.BucketsRPC,
				Owner:            Owner,
				Audience:         meterkit.Operations,
				Stability:        meterkit.Stable,
				SeriesBudgetNote: routeNote,
			}),
			active: set.UpDownCounter(meterkit.Def{
				Name:      "http_server_active_requests",
				Unit:      meterkit.Count("request"),
				Desc:      "Inbound requests in progress.",
				Owner:     Owner,
				Audience:  meterkit.Operations,
				Stability: meterkit.Stable,
			}),
		},
		Client: HTTPClient{
			duration: set.Histogram(meterkit.Def{
				Name:             "http_client_request_duration",
				Unit:             meterkit.Seconds,
				Desc:             "Time of an outbound request, by called service and status class. A failed connection has the status class other.",
				Labels:           []meterkit.Label{peer, statusLabel},
				Buckets:          meterkit.BucketsExternal,
				Owner:            Owner,
				Audience:         meterkit.Operations,
				Stability:        meterkit.Stable,
				SeriesBudgetNote: "Bounded by the number of called services.",
			}),
		},
		Panics: set.Counter(meterkit.Def{
			Name:      prefix + "runner_panics",
			Unit:      meterkit.Count("panic"),
			Desc:      "Panics that the service recovered, by where they happened.",
			Labels:    []meterkit.Label{{Key: "scope", Values: []string{"request", "job", "consumer"}}},
			Owner:     Owner,
			Audience:  meterkit.Operations,
			Stability: meterkit.Stable,
		}),
	}
}

// HTTPServer records inbound requests.
type HTTPServer struct {
	duration *meterkit.Histogram
	active   *meterkit.UpDownCounter
}

// Start marks a request as in progress. Call the returned function when the
// response is written, with the route pattern, the method, and the status.
func (h HTTPServer) Start(ctx context.Context) func(route, method string, status int) {
	start := time.Now()

	h.active.Add(ctx, 1)

	return func(route, method string, status int) {
		h.active.Add(ctx, -1)
		h.Observe(ctx, route, method, status, time.Since(start))
	}
}

// Observe records one finished request. route must be the registered
// pattern. An empty route is recorded as unmatched.
func (h HTTPServer) Observe(ctx context.Context, route, method string, status int, elapsed time.Duration) {
	if route == "" {
		route = "unmatched"
	}

	h.duration.Record(ctx, elapsed.Seconds(), route, strings.ToUpper(method), StatusClass(status))
}

// Duration returns the request duration definition.
func (h HTTPServer) Duration() meterkit.Def { return h.duration.Def() }

// Active returns the in-progress definition.
func (h HTTPServer) Active() meterkit.Def { return h.active.Def() }

// HTTPClient records outbound requests.
type HTTPClient struct {
	duration *meterkit.Histogram
}

// Observe records one outbound request. Pass status 0 when no response came.
func (h HTTPClient) Observe(ctx context.Context, peer string, status int, elapsed time.Duration) {
	h.duration.Record(ctx, elapsed.Seconds(), peer, StatusClass(status))
}

// Duration returns the request duration definition.
func (h HTTPClient) Duration() meterkit.Def { return h.duration.Def() }

// StatusClass returns "2xx" for 200 to 299 and so on, and other for a code
// outside 100 to 599.
func StatusClass(status int) string {
	switch {
	case status >= 100 && status < 200:
		return "1xx"
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500 && status < 600:
		return "5xx"
	default:
		return meterkit.Other
	}
}

// BuildInfo adds a gauge that is always 1 and carries the version and the
// commit of the running binary. A change of its labels marks a deploy.
func (s *Standard) BuildInfo(version, commit string) *meterkit.ObservableGauge {
	return s.set.ObservableGauge(meterkit.Def{
		Name: s.prefix + "build_info",
		Unit: meterkit.Count("build"),
		Desc: "Always 1. The labels are the version and the commit of the running binary.",
		Labels: []meterkit.Label{
			{Key: "version", Max: 1, Doc: "Release version."},
			{Key: "commit", Max: 1, Doc: "Source commit."},
		},
		Owner:     Owner,
		Audience:  meterkit.Operations,
		Stability: meterkit.Stable,
	}, func(_ context.Context, observe meterkit.Observer) {
		observe(1, version, commit)
	})
}

// PoolStats is the state of one connection pool at one moment.
type PoolStats struct {
	// Max is the size limit of the pool.
	Max int
	// InUse are connections that a caller holds.
	InUse int
	// Idle are open connections that nobody holds.
	Idle int
	// WaitCount is how many times a caller had to wait, since the start.
	WaitCount int64
	// WaitDuration is the total time callers waited, since the start.
	WaitDuration time.Duration
}

// Pools reads connection pools at each collection.
type Pools struct {
	pools map[string]func() PoolStats
}

// Pools adds the connection pool gauges. Register each pool before the
// service starts to serve; names is the closed list of pool names.
func (s *Standard) Pools(names ...string) *Pools {
	p := &Pools{pools: map[string]func() PoolStats{}}
	pool := meterkit.Label{Key: "pool", Values: names, Doc: "Pool name, for example the database name."}

	s.set.ObservableGauge(meterkit.Def{
		Name: s.prefix + "db_pool_connections",
		Unit: meterkit.Count("connection"),
		Desc: "Connections of a pool by state. The state max is the size limit.",
		Labels: []meterkit.Label{
			pool, {Key: "state", Values: []string{"in_use", "idle", "max"}},
		},
		Owner:     Owner,
		Audience:  meterkit.Operations,
		Stability: meterkit.Stable,
	}, func(_ context.Context, observe meterkit.Observer) {
		for name, stat := range p.pools {
			st := stat()
			observe(float64(st.InUse), name, "in_use")
			observe(float64(st.Idle), name, "idle")
			observe(float64(st.Max), name, "max")
		}
	})

	s.set.ObservableGauge(meterkit.Def{
		Name:      s.prefix + "db_pool_waits",
		Unit:      meterkit.Count("wait"),
		Desc:      "Times a caller had to wait for a connection, since the start of the process.",
		Labels:    []meterkit.Label{pool},
		Owner:     Owner,
		Audience:  meterkit.Operations,
		Stability: meterkit.Stable,
	}, func(_ context.Context, observe meterkit.Observer) {
		for name, stat := range p.pools {
			observe(float64(stat().WaitCount), name)
		}
	})

	s.set.ObservableGauge(meterkit.Def{
		Name:      s.prefix + "db_pool_wait_time",
		Unit:      meterkit.Seconds,
		Desc:      "Total time callers waited for a connection, since the start of the process.",
		Labels:    []meterkit.Label{pool},
		Owner:     Owner,
		Audience:  meterkit.Operations,
		Stability: meterkit.Stable,
	}, func(_ context.Context, observe meterkit.Observer) {
		for name, stat := range p.pools {
			observe(stat().WaitDuration.Seconds(), name)
		}
	})

	return p
}

// Register adds a pool. stat must be cheap: it runs at each collection. Call
// it before the service starts to serve; it is not safe to call later.
func (p *Pools) Register(name string, stat func() PoolStats) {
	p.pools[name] = stat
}
