package fasthttp

import (
	"testing"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/x/rkit"
)

type nopDelegate struct{}

func (nopDelegate) OnOpen(kit.Conn)            {}
func (nopDelegate) OnClose(uint64)             {}
func (nopDelegate) OnMessage(kit.Conn, []byte) {}

// benchmarkServeREST measures one REST request through the gateway's HTTP
// handler (router, compression wrapper, conn pool, delegate calls) without
// network I/O.
func benchmarkServeREST(b *testing.B, opts ...Option) {
	b.Helper()

	gw, err := New(opts...)
	if err != nil {
		b.Fatal(err)
	}

	bd := gw.(*bundle) //nolint:forcetypeassert
	bd.Subscribe(nopDelegate{})

	for i := range 32 {
		bd.Register(
			"svc", "svc."+rkit.IntToStr(i), kit.JSON,
			REST("GET", "/svc/route"+rkit.IntToStr(i)),
			kit.RawMessage{}, kit.RawMessage{},
		)
	}

	ctx := newRequestCtx("GET", "/svc/route7")

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		ctx.Response.Reset()
		bd.srv.Handler(ctx)
	}

	if ctx.Response.StatusCode() != 200 {
		b.Fatalf("unexpected status: %d", ctx.Response.StatusCode())
	}
}

func BenchmarkServeREST(b *testing.B) {
	b.Run("NoFilter", func(b *testing.B) {
		benchmarkServeREST(b)
	})
	b.Run("WithFilter", func(b *testing.B) {
		benchmarkServeREST(b, WithRouteFilter(func(_, contractID string) bool {
			return contractID != "svc.31"
		}))
	})
}
