package silverhttp

import (
	"context"
	"errors"
	"net"

	"github.com/clubpay/ronykit/kit/disconnect"
)

// Silverlining exposes RemoteAddr but not the socket without hijacking
// the HTTP request. Keep the socket alongside its address on opted-in
// listeners only; no lookup by IP or port is needed.
type trackingListener struct{ net.Listener }

type trackingConn struct {
	net.Conn
	peer peerAddr
}

type peerAddr struct {
	net.Addr
	socket net.Conn
}

func (b *bundle) listener(ln net.Listener) net.Listener {
	if b.trackDisconnect {
		return trackingListener{ln}
	}

	return ln
}

func (l trackingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	return &trackingConn{Conn: conn, peer: peerAddr{Addr: conn.RemoteAddr(), socket: conn}}, nil
}

func (c *trackingConn) RemoteAddr() net.Addr {
	return &c.peer
}

func (c *httpConn) WatchDisconnect(cancel context.CancelFunc) (func(), error) {
	addr, ok := c.ctx.RemoteAddr().(*peerAddr)
	if !ok {
		return nil, errors.ErrUnsupported
	}

	return disconnect.WatchSocket(addr.socket, cancel)
}
