package disconnect

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSignal(t *testing.T) {
	var s Signal
	watch := func() (context.Context, func()) {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		stop, err := s.WatchDisconnect(cancel)
		require.NoError(t, err)
		return ctx, stop
	}
	finished, stop := watch()
	stop()
	a, aStop := watch()
	b, bStop := watch()
	s.Disconnect()
	s.Disconnect()
	late, lateStop := watch()
	for _, c := range []context.Context{a, b, late} {
		require.ErrorIs(t, c.Err(), context.Canceled)
	}
	aStop()
	bStop()
	lateStop()
	require.NoError(t, finished.Err())
}

func TestConcurrentDisconnect(t *testing.T) {
	var s Signal
	var wg sync.WaitGroup
	parent, finish := context.WithTimeout(t.Context(), 3*time.Second)
	defer finish()
	for range 100 {
		wg.Go(func() {
			ctx, cancel := context.WithCancel(parent)
			defer cancel()
			stop, _ := s.WatchDisconnect(cancel)
			defer stop()
			<-ctx.Done()
			if ctx.Err() != context.Canceled {
				t.Error("missing signal")
			}
		})
	}
	s.Disconnect()
	wg.Wait()
}
