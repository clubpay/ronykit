// Package disconnect supplies client disconnect notifications for gateways.
package disconnect

import (
	"context"
	"sync"
)

// Signal tracks the in-flight requests on one multiplexed connection.
// Its zero value is ready for use.
type Signal struct {
	mu     sync.Mutex
	closed bool
	active map[*context.CancelFunc]struct{}
}

// WatchDisconnect implements kit.DisconnectWatcher without a waiting goroutine.
func (s *Signal) WatchDisconnect(cancel context.CancelFunc) (func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()

		return func() {}, nil
	}

	if s.active == nil {
		s.active = make(map[*context.CancelFunc]struct{})
	}

	s.active[&cancel] = struct{}{}
	s.mu.Unlock()

	return func() {
		s.mu.Lock()
		delete(s.active, &cancel)
		s.mu.Unlock()
	}, nil
}

// Disconnect cancels only requests still subscribed when the connection closes.
func (s *Signal) Disconnect() {
	s.mu.Lock()
	s.closed = true
	active := s.active
	s.active = nil
	s.mu.Unlock()

	for cancel := range active {
		(*cancel)()
	}
}
