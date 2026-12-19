package supervisor

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/stubbedev/phix/internal/unit"
)

type listener struct {
	spec   unit.Listen
	closer io.Closer
	file   *os.File
}

type socketWatch struct {
	stop *os.File
}

func listenOne(spec unit.Listen, s *unit.SocketConfig) (listener, error) {
	unixPath := spec.Network.Unix()
	if unixPath {
		if err := os.MkdirAll(filepath.Dir(spec.Address), s.DirectoryMode); err != nil {
			return listener{}, fmt.Errorf("creating the directory of %s: %w", spec.Address, err)
		}
		if info, err := os.Lstat(spec.Address); err == nil && info.Mode()&fs.ModeSocket != 0 {
			if err := os.Remove(spec.Address); err != nil {
				return listener{}, fmt.Errorf("removing the stale socket %s: %w", spec.Address, err)
			}
		}
	}
	closer, file, err := bind(spec)
	if err != nil {
		return listener{}, fmt.Errorf("listening on %s: %w", spec, err)
	}
	if unixPath {
		if err := os.Chmod(spec.Address, s.SocketMode); err != nil {
			return listener{}, errors.Join(fmt.Errorf("setting the mode of %s: %w", spec.Address, err), file.Close(), closer.Close())
		}
	}
	return listener{spec: spec, closer: closer, file: file}, nil
}

type fileSocket interface {
	io.Closer
	File() (*os.File, error)
}

func bind(spec unit.Listen) (io.Closer, *os.File, error) {
	network := spec.Network.String()
	var (
		sock fileSocket
		err  error
	)
	switch spec.Network {
	case unit.NetworkUnixStream, unit.NetworkUnixSeqPacket:
		var l *net.UnixListener
		if l, err = net.ListenUnix(network, &net.UnixAddr{Name: spec.Address, Net: network}); err == nil {
			l.SetUnlinkOnClose(false)
			sock = l
		}
	case unit.NetworkUnixDatagram:
		sock, err = net.ListenUnixgram(network, &net.UnixAddr{Name: spec.Address, Net: network})
	case unit.NetworkTCP:
		var addr *net.TCPAddr
		if addr, err = net.ResolveTCPAddr(network, spec.Address); err == nil {
			sock, err = net.ListenTCP(network, addr)
		}
	case unit.NetworkUDP:
		var addr *net.UDPAddr
		if addr, err = net.ResolveUDPAddr(network, spec.Address); err == nil {
			sock, err = net.ListenUDP(network, addr)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	file, err := sock.File()
	if err != nil {
		return nil, nil, errors.Join(err, sock.Close())
	}
	return sock, file, nil
}

func (m *Manager) startSocket(st *state) error {
	s := st.u.Socket
	for _, spec := range s.Listen {
		l, err := listenOne(spec, s)
		if err != nil {
			m.closeListeners(st)
			return err
		}
		st.listeners = append(st.listeners, l)
	}
	m.setState(st, StateActive, SubListening)
	m.ulog(st, "Listening on %s", listenSummary(st))
	m.unitActivated(st)
	if svc := m.states[s.Service]; svc == nil || !svc.running() {
		m.armSocket(st)
	}
	return nil
}

func listenSummary(st *state) string {
	parts := make([]string, len(st.listeners))
	for i, l := range st.listeners {
		parts[i] = l.spec.String()
	}
	return strings.Join(parts, ", ")
}

func (m *Manager) stopSocket(st *state) {
	m.disarmSocket(st)
	m.closeListeners(st)
	if st.running() {
		m.setState(st, StateInactive, SubDead)
		m.unitDeactivated(st)
	}
}

func (m *Manager) closeListeners(st *state) {
	for _, l := range st.listeners {
		if err := errors.Join(l.file.Close(), l.closer.Close()); err != nil && !errors.Is(err, net.ErrClosed) {
			m.ulog(st, "closing %s: %v", l.spec, err)
		}
		if l.spec.Network.Unix() && st.u.Socket.RemoveOnStop {
			if err := os.Remove(l.spec.Address); err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.ulog(st, "removing %s: %v", l.spec.Address, err)
			}
		}
	}
	st.listeners = nil
}

func (m *Manager) armSocket(st *state) {
	if st.watch != nil || len(st.listeners) == 0 {
		return
	}
	r, w, err := os.Pipe()
	if err != nil {
		m.ulog(st, "creating the watch pipe: %v", err)
		m.failSocket(st)
		return
	}
	watch := &socketWatch{stop: w}
	st.watch = watch
	m.setState(st, StateActive, SubListening)
	fds := make([]unix.PollFd, 0, len(st.listeners)+1)
	for _, l := range st.listeners {
		fds = append(fds, unix.PollFd{Fd: int32(l.file.Fd()), Events: unix.POLLIN}) //nolint:gosec
	}
	fds = append(fds, unix.PollFd{Fd: int32(r.Fd()), Events: unix.POLLIN}) //nolint:gosec
	go func() {
		defer r.Close()
		triggered, err := pollUntilReady(fds)
		m.post(func() {
			if st.watch != watch {
				return
			}
			st.watch = nil
			if closeErr := watch.stop.Close(); closeErr != nil {
				m.ulog(st, "closing the watch pipe: %v", closeErr)
			}
			switch {
			case err != nil:
				m.ulog(st, "waiting for connections: %v", err)
				m.failSocket(st)
			case triggered:
				m.socketTriggered(st)
			}
		})
	}()
}

func pollUntilReady(fds []unix.PollFd) (bool, error) {
	for {
		_, err := unix.Poll(fds, -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		stop := fds[len(fds)-1]
		if stop.Revents != 0 {
			return false, nil
		}
		for _, fd := range fds[:len(fds)-1] {
			if fd.Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
				return false, fmt.Errorf("listening socket fd %d reported an error", fd.Fd)
			}
			if fd.Revents != 0 {
				return true, nil
			}
		}
	}
}

func (m *Manager) disarmSocket(st *state) {
	w := st.watch
	if w == nil {
		return
	}
	st.watch = nil
	if _, err := w.stop.Write([]byte{0}); err != nil {
		m.ulog(st, "stopping the connection watch: %v", err)
	}
	if err := w.stop.Close(); err != nil {
		m.ulog(st, "closing the watch pipe: %v", err)
	}
}

func (m *Manager) socketTriggered(st *state) {
	target := st.u.Socket.Service
	svc := m.states[target]
	if svc == nil || svc.removed {
		m.ulog(st, "Cannot activate %s: it is not loaded", target)
		m.failSocket(st)
		return
	}
	m.setState(st, StateActive, SubRunning)
	if svc.running() || m.jobs[target] != nil {
		return
	}
	m.ulog(st, "Incoming traffic, starting %s", target)
	m.enqueueStart(target, func(err error) {
		if err != nil {
			m.ulog(st, "Starting %s failed: %v", target, err)
			m.failSocket(st)
		}
	})
}

func (m *Manager) failSocket(st *state) {
	m.disarmSocket(st)
	m.closeListeners(st)
	st.result = ResultServiceStartFailed
	m.setState(st, StateFailed, SubFailed)
	m.unitDeactivated(st)
}

func (m *Manager) retrigger(st *state) {
	switch {
	case st.u.Timer != nil:
		m.schedule(st)
	case st.u.Socket != nil && st.active == StateActive:
		svc := m.states[st.u.Socket.Service]
		if svc != nil && svc.running() {
			m.disarmSocket(st)
			m.setState(st, StateActive, SubRunning)
			return
		}
		m.armSocket(st)
	}
}

func (m *Manager) socketFiles(st *state) ([]*os.File, []string) {
	var (
		files []*os.File
		names []string
	)
	for _, n := range m.graph.triggeredBy[st.name()] {
		sock := m.states[n]
		if sock == nil || sock.u.Socket == nil {
			continue
		}
		for _, l := range sock.listeners {
			files = append(files, l.file)
			names = append(names, sock.u.Socket.FDName)
		}
	}
	return files, names
}

func listenEnv(env unit.Env, names []string) unit.Env {
	env = env.Clone()
	delete(env, envListenPID)
	env[envListenFDs] = strconv.Itoa(len(names))
	env[envListenFDNames] = strings.Join(names, listenFDNamesSep)
	return env
}
