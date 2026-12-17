package disconnect

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Share one epoll descriptor and one waiter for the process. Neither is
// started until a request explicitly opts in.
var sharedPoller = poller{fd: -1, create: unix.EpollCreate1, wait: unix.EpollWait}

type watch struct {
	socket syscall.RawConn
	cancel context.CancelFunc
}

type poller struct {
	fd     int
	create func(int) (int, error)
	wait   func(int, []unix.EpollEvent, int) (int, error)
	mu     sync.Mutex
	next   uint64
	active map[uint64]watch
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

	return sharedPoller.watch(raw, cancel)
}

func (p *poller) watch(raw syscall.RawConn, cancel context.CancelFunc) (func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.fd < 0 {
		if p.active != nil {
			// The existing waiter owns recovery. Never start a second one.
			return nil, unix.EAGAIN
		}

		fd, err := p.create(unix.EPOLL_CLOEXEC)
		if err != nil {
			return nil, err
		}

		p.fd = fd

		p.active = make(map[uint64]watch)
		go p.run()
	}

	// A queued event can outlive DEL and even fd reuse. Store a unique
	// registration ID in epoll's 64-bit user data, not the socket fd.
	p.next++
	id := p.next

	if err := register(p.fd, id, raw); err != nil {
		return nil, err
	}

	p.active[id] = watch{socket: raw, cancel: cancel}

	return func() { p.stop(id) }, nil
}

func register(epfd int, id uint64, raw syscall.RawConn) error {
	event := unix.EpollEvent{
		Events: unix.EPOLLRDHUP | unix.EPOLLONESHOT,
		Fd:     int32(id),
		Pad:    int32(id >> 32),
	}

	var addErr error

	err := raw.Control(func(fd uintptr) {
		addErr = unix.EpollCtl(epfd, unix.EPOLL_CTL_ADD, int(fd), &event)
	})

	return errors.Join(err, addErr)
}

func (p *poller) stop(id uint64) context.CancelFunc {
	p.mu.Lock()
	defer p.mu.Unlock()

	w, ok := p.active[id]
	if !ok {
		return nil
	}

	delete(p.active, id)

	if p.fd < 0 {
		return w.cancel
	}

	// Control pins the fd during DEL. Closing a socket also removes it.
	_ = w.socket.Control(func(fd uintptr) {
		_ = unix.EpollCtl(p.fd, unix.EPOLL_CTL_DEL, int(fd), nil)
	})

	return w.cancel
}

// Rebuild under the same lock as ADD and DEL. A peer that disconnected
// during the swap is still visible when its socket is registered again.
func (p *poller) recoverWait(waitErr error) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !errors.Is(waitErr, unix.EBADF) && !errors.Is(waitErr, unix.EINVAL) {
		_ = unix.Close(p.fd)
	}

	p.fd = -1
	for delay := 10 * time.Millisecond; len(p.active) != 0; delay = min(2*delay, time.Second) {
		fd, err := p.create(unix.EPOLL_CLOEXEC)
		if err == nil {
			p.fd = fd
			for id, w := range p.active {
				if err := register(fd, id, w.socket); err != nil {
					slog.Error("disconnect: cannot restore watch", "error", err)
					delete(p.active, id)
				}
			}

			return true
		}

		p.mu.Unlock()
		slog.Error("disconnect: cannot rebuild epoll, retrying", "error", err)
		time.Sleep(delay)
		p.mu.Lock()
	}

	p.active = nil

	return false
}

func (p *poller) run() {
	var events [128]unix.EpollEvent

	for {
		n, err := p.wait(p.fd, events[:], -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}

		if err != nil {
			slog.Error("disconnect: epoll wait failed", "error", err)

			if !p.recoverWait(err) {
				return
			}

			time.Sleep(10 * time.Millisecond)

			continue
		}

		for _, e := range events[:n] {
			id := uint64(uint32(e.Pad))<<32 | uint64(uint32(e.Fd))
			if cancel := p.stop(id); cancel != nil {
				cancel()
			}
		}
	}
}
