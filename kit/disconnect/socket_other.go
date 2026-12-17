//go:build !linux

package disconnect

import (
	"context"
	"errors"
	"net"
)

// WatchSocket requires Linux epoll. Other transports can use Signal.
func WatchSocket(_ net.Conn, _ context.CancelFunc) (func(), error) {
	return nil, errors.ErrUnsupported
}
