package stub

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/valyala/fasthttp"
)

// startSlowServer starts a server whose "/slow" path blocks until the test ends
// and whose "/fast" path answers after a short delay. It counts the requests it
// receives.
func startSlowServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32

	release := make(chan struct{})
	host, stop := startFastHTTPServer(t, func(ctx *fasthttp.RequestCtx) {
		hits.Add(1)

		switch string(ctx.Path()) {
		case "/slow":
			select {
			case <-release:
			case <-time.After(10 * time.Second):
			}
		default:
			time.Sleep(50 * time.Millisecond)
		}

		ctx.SetStatusCode(http.StatusOK)
		ctx.SetBodyString("done")
	})
	t.Cleanup(func() {
		close(release)
		stop()
	})

	return host, &hits
}

func TestRESTCtxRunHonorsContextDeadline(t *testing.T) {
	host, _ := startSlowServer(t)
	s := New(host, WithReadTimeout(5*time.Second))

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	rest := s.REST().GET("/slow")
	defer rest.Release()

	start := time.Now()
	rest.Run(ctx)
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("Run returned after %v, want about 200ms", elapsed)
	}

	if rest.Err() == nil {
		t.Fatal("expected an error")
	}

	if !errors.Is(rest.Error(), context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", rest.Error())
	}
}

func TestRESTCtxRunHonorsContextCancel(t *testing.T) {
	host, _ := startSlowServer(t)
	s := New(host, WithReadTimeout(5*time.Second))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	rest := s.REST().GET("/slow")
	defer rest.Release()

	start := time.Now()
	rest.Run(ctx)
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("Run returned after %v, want about 100ms", elapsed)
	}

	if !errors.Is(rest.Error(), context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", rest.Error())
	}
}

func TestRESTCtxRunCanceledContextDoesNotSend(t *testing.T) {
	host, hits := startSlowServer(t)
	s := New(host)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	handlerCalled := false
	rest := s.REST().
		GET("/fast").
		DefaultResponseHandler(func(context.Context, RESTResponse) *Error {
			handlerCalled = true

			return nil
		}).
		Run(ctx)
	defer rest.Release()

	if !errors.Is(rest.Error(), context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", rest.Error())
	}

	if rest.Err().Code() != http.StatusInternalServerError {
		t.Fatalf("unexpected error code: %d", rest.Err().Code())
	}

	if handlerCalled {
		t.Fatal("response handler must not run")
	}

	// Give a request that was sent by mistake time to reach the server.
	time.Sleep(100 * time.Millisecond)

	if n := hits.Load(); n != 0 {
		t.Fatalf("server got %d requests, want 0", n)
	}
}

func TestRESTCtxRunExpiredDeadlineDoesNotSend(t *testing.T) {
	host, hits := startSlowServer(t)
	s := New(host)

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	rest := s.REST().GET("/fast").Run(ctx)
	defer rest.Release()

	if !errors.Is(rest.Error(), context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", rest.Error())
	}

	time.Sleep(100 * time.Millisecond)

	if n := hits.Load(); n != 0 {
		t.Fatalf("server got %d requests, want 0", n)
	}
}

func TestRESTCtxRunWithoutDeadlineKeepsReadTimeout(t *testing.T) {
	host, _ := startSlowServer(t)
	s := New(host, WithReadTimeout(300*time.Millisecond))

	// A fast call succeeds.
	ok := s.REST().GET("/fast").Run(context.Background())
	defer ok.Release()

	if ok.Err() != nil {
		t.Fatalf("unexpected error: %v", ok.Err())
	}

	if got := string(ok.GetBody()); got != "done" {
		t.Fatalf("unexpected body: %q", got)
	}

	// A slow call still ends at the stub's read timeout.
	slow := s.REST().GET("/slow")
	defer slow.Release()

	start := time.Now()
	slow.Run(context.Background())
	elapsed := time.Since(start)

	if slow.Err() == nil {
		t.Fatal("expected a timeout error")
	}

	if !errors.Is(slow.Error(), fasthttp.ErrTimeout) {
		t.Fatalf("expected fasthttp.ErrTimeout, got %v", slow.Error())
	}

	if elapsed < 250*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("Run returned after %v, want about 300ms", elapsed)
	}
}

func TestRESTCtxRunWithLongDeadlineReturnsResponse(t *testing.T) {
	host, _ := startSlowServer(t)
	s := New(host, WithReadTimeout(5*time.Second))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var handled string

	rest := s.REST().
		GET("/fast").
		SetHeader("X-Test", "1").
		SetOKHandler(func(_ context.Context, r RESTResponse) *Error {
			handled = string(r.GetBody())

			return nil
		}).
		Run(ctx)
	defer rest.Release()

	if rest.Err() != nil {
		t.Fatalf("unexpected error: %v", rest.Err())
	}

	if rest.StatusCode() != http.StatusOK || handled != "done" {
		t.Fatalf("unexpected response: %d %q", rest.StatusCode(), handled)
	}

	if got := string(rest.CopyBody(nil)); got != "done" {
		t.Fatalf("unexpected body: %q", got)
	}
}

func TestRESTCtxAutoRunHonorsContextDeadline(t *testing.T) {
	host, _ := startSlowServer(t)
	s := New(host, WithReadTimeout(5*time.Second))

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	rest := s.REST().SetMethod(http.MethodGet)
	defer rest.Release()

	start := time.Now()
	rest.AutoRun(ctx, "/slow", kit.JSON, &struct{}{})
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("AutoRun returned after %v, want about 200ms", elapsed)
	}

	if !errors.Is(rest.Error(), context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", rest.Error())
	}
}

// lateCtx has a deadline, but its Done channel never closes. It fixes the order
// of a race: the request times out before the context reports its deadline.
type lateCtx struct {
	context.Context

	deadline time.Time
	done     chan struct{}
}

func (c lateCtx) Deadline() (time.Time, bool) { return c.deadline, true }
func (c lateCtx) Done() <-chan struct{}       { return c.done }

func TestRESTCtxRunRequestTimeoutBeforeContext(t *testing.T) {
	host, _ := startSlowServer(t)

	testCases := []struct {
		name         string
		readTimeout  time.Duration
		deadline     time.Duration
		done         chan struct{}
		wantDeadline bool
	}{
		{name: "context deadline", readTimeout: 5 * time.Second, deadline: 100 * time.Millisecond, done: make(chan struct{}), wantDeadline: true},
		{name: "context deadline, no done channel", readTimeout: 5 * time.Second, deadline: 100 * time.Millisecond, wantDeadline: true},
		{name: "read timeout", readTimeout: 100 * time.Millisecond, deadline: 5 * time.Second, done: make(chan struct{})},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := lateCtx{Context: context.Background(), deadline: time.Now().Add(tc.deadline), done: tc.done}

			rest := New(host, WithReadTimeout(tc.readTimeout)).REST().GET("/slow")
			defer rest.Release()

			rest.Run(ctx)

			if rest.Err() == nil {
				t.Fatal("expected an error")
			}

			if !errors.Is(rest.Error(), fasthttp.ErrTimeout) {
				t.Fatalf("expected fasthttp.ErrTimeout, got %v", rest.Error())
			}

			if got := errors.Is(rest.Error(), context.DeadlineExceeded); got != tc.wantDeadline {
				t.Fatalf("is context.DeadlineExceeded = %v, want %v: %v", got, tc.wantDeadline, rest.Error())
			}
		})
	}
}
