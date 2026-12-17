package kit

import "context"

func watchRequest(parent context.Context, w DisconnectWatcher) (context.Context, func(), error) {
	var link *requestParent
	if parent.Done() != nil && parent.Err() == nil {
		link = &requestParent{Context: parent, done: make(chan struct{})}
		parent = link
	}

	request, cancel := context.WithCancel(parent)

	stop, err := w.WatchDisconnect(cancel)
	if err != nil {
		cancel()

		return nil, nil, err
	}

	if link == nil || link.stop == nil {
		return request, stop, nil
	}

	return request, func() {
		stop()
		link.stop()
	}, nil
}

// A direct WithCancel child stays in the parent's children list until canceled.
// Give the single child a distinct Done signal and a removable AfterFunc
// subscription instead. WithCancel still propagates the parent's exact
// Err, Cause, deadline and values to the entire request tree.
type requestParent struct {
	context.Context //nolint:containedctx // Context decorator for one request.
	done            chan struct{}
	stop            func() bool
}

func (p *requestParent) Done() <-chan struct{} {
	return p.done
}

func (p *requestParent) AfterFunc(f func()) func() bool {
	p.stop = context.AfterFunc(p.Context, func() {
		close(p.done)
		f()
	})

	return p.stop
}
