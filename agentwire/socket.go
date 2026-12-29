package agentwire

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	socketMode         = 0o600
	socketProbeTimeout = 250 * time.Millisecond
	// Windows has a number of its own for a refused connection, WSAECONNREFUSED, which no other system uses.
	errRefusedOnWindows = syscall.Errno(10061)
)

// Serialize stale-path recovery and owned-path removal within this application.
var socketListenMu sync.Mutex

// SocketListener removes its socket file on Close only while the path is still its own: Go would otherwise
// unlink whatever socket sits there, such as one a newer process bound after removing this one.
type SocketListener struct {
	*net.UnixListener
	path  string
	bound fs.FileInfo
}

// ListenSocket binds an owner-only socket, reclaiming only an unchanged socket that refuses connections.
func ListenSocket(ctx context.Context, path string) (*SocketListener, error) {
	socketListenMu.Lock()
	defer socketListenMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}
	if err := removeStaleSocket(ctx, path); err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	unix, ok := listener.(*net.UnixListener)
	if !ok {
		return nil, errors.Join(fmt.Errorf("listen: %T is not a unix socket", listener), listener.Close())
	}
	unix.SetUnlinkOnClose(false)
	bound, err := os.Lstat(path)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("inspect socket: %w", err), unix.Close())
	}
	if bound.Mode()&os.ModeSocket == 0 {
		return nil, errors.Join(fmt.Errorf("socket path %s changed while binding", path), unix.Close())
	}
	owned := &SocketListener{UnixListener: unix, path: path, bound: bound}
	if err := os.Chmod(path, socketMode); err != nil {
		return nil, errors.Join(fmt.Errorf("restrict socket: %w", err), owned.close())
	}
	return owned, nil
}

func removeStaleSocket(ctx context.Context, path string) error {
	previous, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect socket: %w", err)
	}
	if previous.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("socket path %s is not a socket", path)
	}
	probe, cancel := context.WithTimeout(ctx, socketProbeTimeout)
	defer cancel()
	conn, dialErr := (&net.Dialer{}).DialContext(probe, "unix", path)
	if dialErr == nil {
		_ = conn.Close()
		return fmt.Errorf("socket %s is already listening", path)
	}
	if err := probe.Err(); err != nil {
		return fmt.Errorf("probe socket: %w", err)
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, errRefusedOnWindows) {
		return fmt.Errorf("probe socket: %w", dialErr)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect stale socket: %w", err)
	}
	if current.Mode()&os.ModeSocket == 0 || !os.SameFile(previous, current) {
		return fmt.Errorf("socket %s changed while probing", path)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}

func (l *SocketListener) Close() error {
	socketListenMu.Lock()
	defer socketListenMu.Unlock()
	return l.close()
}

func (l *SocketListener) close() error {
	err := l.UnixListener.Close()
	if current, statErr := os.Lstat(l.path); statErr == nil && current.Mode()&os.ModeSocket != 0 && os.SameFile(current, l.bound) {
		err = errors.Join(err, os.Remove(l.path))
	}
	return err
}
