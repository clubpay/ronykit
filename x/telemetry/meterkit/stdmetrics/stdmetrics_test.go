package stdmetrics_test

import (
	"context"
	"testing"
	"time"

	"github.com/clubpay/ronykit/x/telemetry/meterkit"
	"github.com/clubpay/ronykit/x/telemetry/meterkit/metertest"
	"github.com/clubpay/ronykit/x/telemetry/meterkit/stdmetrics"
	"github.com/stretchr/testify/require"
)

func TestStandardSetIsValid(t *testing.T) {
	set := meterkit.NewSet("app")
	std := stdmetrics.New(set, "app_")
	std.BuildInfo("1.2.3", "abc123")
	std.Pools("main", "audit")

	require.Empty(t, set.Validate(meterkit.DefaultRules("app_")))
}

func TestHTTPServer(t *testing.T) {
	set := meterkit.NewSet("app")
	std := stdmetrics.New(set, "app_")
	rec := metertest.New(t, set)
	ctx := context.Background()

	done := std.Server.Start(ctx)
	require.Equal(t, int64(1), rec.Count(std.Server.Active()))

	done("/tasks/{id}", "get", 200)
	require.Equal(t, int64(0), rec.Count(std.Server.Active()))

	std.Server.Observe(ctx, "/tasks/{id}", "GET", 503, 30*time.Millisecond)
	std.Server.Observe(ctx, "", "PURGE", 404, time.Millisecond)

	require.Equal(t, uint64(1), rec.Histogram(std.Server.Duration(), "/tasks/{id}", "GET", "2xx").Count)
	require.Equal(t, uint64(1), rec.Histogram(std.Server.Duration(), "/tasks/{id}", "GET", "5xx").Count)
	require.Equal(t, uint64(1), rec.Histogram(std.Server.Duration(), "unmatched", meterkit.Other, "4xx").Count)
}

func TestHTTPClientPanicsBuildInfoPools(t *testing.T) {
	set := meterkit.NewSet("app")
	std := stdmetrics.New(set, "app_")
	build := std.BuildInfo("1.2.3", "abc123")
	pools := std.Pools("main")
	pools.Register("main", func() stdmetrics.PoolStats {
		return stdmetrics.PoolStats{Max: 10, InUse: 3, Idle: 2, WaitCount: 4, WaitDuration: 1500 * time.Millisecond}
	})

	rec := metertest.New(t, set)
	ctx := context.Background()

	std.Client.Observe(ctx, "iam", 200, 80*time.Millisecond)
	std.Client.Observe(ctx, "iam", 0, time.Second)
	std.Panics.Add(ctx, 1, "request")

	require.Equal(t, uint64(1), rec.Histogram(std.Client.Duration(), "iam", "2xx").Count)
	require.Equal(t, uint64(1), rec.Histogram(std.Client.Duration(), "iam", meterkit.Other).Count)
	require.Equal(t, int64(1), rec.Count(std.Panics.Def(), "request"))

	v, ok := rec.Value(build.Def(), "1.2.3", "abc123")
	require.True(t, ok)
	require.InDelta(t, 1, v, 0)

	for _, d := range set.Defs() {
		switch d.Name {
		case "app_db_pool_connections":
			inUse, _ := rec.Value(d, "main", "in_use")
			limit, _ := rec.Value(d, "main", "max")
			require.InDelta(t, 3, inUse, 0)
			require.InDelta(t, 10, limit, 0)
		case "app_db_pool_wait_time":
			waited, _ := rec.Value(d, "main")
			require.InDelta(t, 1.5, waited, 1e-9)
		}
	}
}

func TestStatusClass(t *testing.T) {
	for status, want := range map[int]string{
		101: "1xx", 200: "2xx", 204: "2xx", 302: "3xx", 404: "4xx", 500: "5xx", 599: "5xx",
		0: meterkit.Other, 99: meterkit.Other, 600: meterkit.Other, -1: meterkit.Other,
	} {
		require.Equal(t, want, stdmetrics.StatusClass(status), status)
	}
}
