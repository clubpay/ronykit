package disconnect

import (
	"context"
	"errors"
	"net"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// Share one epoll descriptor and one waiter for the process. Neither is
// started until a request explicitly opts in.
var sharedPoller = sync.OnceValues(func() (*poller, error) {
	fd, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		return nil, err
	}

	p := &poller{fd: fd, active: make(map[uint64]context.CancelFunc)}
	go p.run()

	return p, nil
})

type poller struct {
	fd     int
	mu     sync.Mutex
	next   uint64
	active map[uint64]context.CancelFunc
}

// WatchSocket watches the peer's write-side shutdown (including a TCP
// half-close) or socket error without consuming pipelined bytes. Call the
// returned function once before allowing the next request on this connection.
func WatchSocket(conn net.Conn, cancel context.CancelFunc) (func(), error) {
	if wrapped, ok := conn.(interface{ NetConn() net.Conn }); ok {
		conn = wrapped.NetConn()
	}

	c, ok := conn.(syscall.Conn)
	if !ok {
		return nil, errors.ErrUnsupported
	}

	raw, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}

	p, err := sharedPoller()
	if err != nil {
		return nil, err
	}

	return p.watch(raw, cancel)
}

func (p *poller) watch(raw syscall.RawConn, cancel context.CancelFunc) (func(), error) {
	// A queued event can outlive DEL and even fd reuse. Store a unique
	// registration ID in epoll's 64-bit user data, not the socket fd.
	p.mu.Lock()
	p.next++
	id := p.next
	p.active[id] = cancel
	p.mu.Unlock()

	event := unix.EpollEvent{
		Events: unix.EPOLLRDHUP | unix.EPOLLONESHOT,
		Fd:     int32(id),
		Pad:    int32(id >> 32),
	}

	var addErr error

	err := raw.Control(func(fd uintptr) {
		addErr = unix.EpollCtl(p.fd, unix.EPOLL_CTL_ADD, int(fd), &event)
	})
	if err != nil || addErr != nil {
		p.remove(id)

		return nil, errors.Join(err, addErr)
	}

	return func() {
		p.remove(id)
		// Control pins the fd only for this call. A closed socket has
		// already been removed by the kernel.
		_ = raw.Control(func(fd uintptr) {
			_ = unix.EpollCtl(p.fd, unix.EPOLL_CTL_DEL, int(fd), nil)
		})
	}, nil
}

func (p *poller) remove(id uint64) context.CancelFunc {
	p.mu.Lock()
	defer p.mu.Unlock()

	cancel := p.active[id]
	delete(p.active, id)

	return cancel
}

func (p *poller) run() {
	var events [128]unix.EpollEvent

	for {
		n, err := unix.EpollWait(p.fd, events[:], -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}

		if err != nil {
			return
		}

		for _, e := range events[:n] {
			id := uint64(uint32(e.Pad))<<32 | uint64(uint32(e.Fd))
			if cancel := p.remove(id); cancel != nil {
				cancel()
			}
		}
	}
}
