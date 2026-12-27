package reflector_test

import (
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/clubpay/ronykit/x/rkit/reflector"

	"github.com/stretchr/testify/require"
)

// Services register their messages while they are built, and a stub that is already
// running loads types at the same time. An unguarded map ends the process here with
// "concurrent map read and map write", also without the race detector.
func TestRegisterWhileLoading(t *testing.T) {
	const (
		types   = 500
		readers = 4
	)

	messages := make([]any, types)
	for i := range messages {
		messages[i] = reflect.New(reflect.StructOf([]reflect.StructField{{
			Name: fmt.Sprintf("Field%d", i),
			Type: reflect.TypeFor[string](),
			Tag:  reflect.StructTag(fmt.Sprintf(`json:"field%d"`, i)),
		}})).Interface()
	}

	var (
		r    = reflector.New()
		wg   sync.WaitGroup
		done = make(chan struct{})
	)

	for range readers {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					for _, m := range messages {
						r.Load(m, "json")
					}
				}
			}
		})
	}

	for range 20 {
		for _, m := range messages {
			reflector.Register(m, "json")
		}
	}

	close(done)
	wg.Wait()

	for i, m := range messages {
		fields, ok := r.Load(m, "json").ByTag("json")
		require.True(t, ok)
		require.Contains(t, fields, fmt.Sprintf("field%d", i))
	}
}
