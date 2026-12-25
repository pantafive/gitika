package agentwire_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/testfile"
)

// macOS caps a unix socket path at 104 bytes, which t.TempDir often exceeds.
func socketPath(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "gk")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	return filepath.Join(directory, "agent.sock")
}

func TestSocketListenerIsOwnerOnlyAndRemovesItsFileOnClose(t *testing.T) {
	path := socketPath(t)
	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)

	require.NoError(t, listener.Close())

	assert.Equal(t, testfile.Mode(0o600), info.Mode().Perm())
	assert.NoFileExists(t, path)
}

// A restarted process binds the path anew while the old one is still exiting; the old one's Close removed it.
func TestSocketListenerLeavesTheSocketThatReplacedIt(t *testing.T) {
	path := socketPath(t)
	older, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	newer, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, newer.Close()) })

	require.NoError(t, older.Close())

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestListenSocketDoesNotReplaceLiveOwner(t *testing.T) {
	path := socketPath(t)
	owner, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, owner.Close()) })
	before, err := os.Lstat(path)
	require.NoError(t, err)

	other, err := agentwire.ListenSocket(t.Context(), path)
	require.ErrorContains(t, err, "already listening")
	require.Nil(t, other)
	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assert.Equal(t, testfile.Mode(0o600), after.Mode().Perm())
	// A successful probe reached the existing listener, not a replacement.
	probe, err := owner.Accept()
	require.NoError(t, err)
	require.NoError(t, probe.Close())
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	accepted, err := owner.Accept()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.NoError(t, accepted.Close())
}

func TestListenSocketLeavesOrdinaryFileUntouched(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.WriteFile(path, []byte("not a socket"), 0o600))
	before, err := os.Lstat(path)
	require.NoError(t, err)

	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.ErrorContains(t, err, "not a socket")
	require.Nil(t, listener)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "not a socket", string(contents))
	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
}

func TestListenSocketLeavesSymlinkUntouched(t *testing.T) {
	path := socketPath(t)
	target := path + ".target"
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: target, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())
	require.NoError(t, os.Symlink(target, path))
	before, err := os.Lstat(path)
	require.NoError(t, err)
	targetBefore, err := os.Lstat(target)
	require.NoError(t, err)

	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.ErrorContains(t, err, "not a socket")
	require.Nil(t, listener)
	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	targetAfter, err := os.Lstat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(targetBefore, targetAfter))
}

func TestListenSocketLeavesCancelledSocketUntouched(t *testing.T) {
	path := socketPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())
	before, err := os.Lstat(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	listener, err := agentwire.ListenSocket(ctx, path)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, listener)
	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
}

func TestListenSocketRecoversStaleSocketAndRestrictsDirectory(t *testing.T) {
	path := socketPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())

	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, listener.Close())
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, os.ErrNotExist)

	path = filepath.Join(filepath.Dir(path), "new", "agent.sock")
	listener, err = agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, listener.Close()) })
	info, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o700), info.Mode().Perm())
}

func TestListenSocketSerializesStaleAcquisition(t *testing.T) {
	path := socketPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())
	type result struct {
		listener *agentwire.SocketListener
		err      error
	}
	const attempts = 8
	start := make(chan struct{})
	results := make(chan result, attempts)
	for range attempts {
		go func() {
			<-start
			listener, err := agentwire.ListenSocket(t.Context(), path)
			results <- result{listener: listener, err: err}
		}()
	}
	close(start)
	var owners []*agentwire.SocketListener
	for range attempts {
		got := <-results
		if got.err != nil {
			require.ErrorContains(t, got.err, "already listening")
			require.Nil(t, got.listener)
			continue
		}
		owners = append(owners, got.listener)
		t.Cleanup(func() { require.NoError(t, got.listener.Close()) })
	}
	require.Len(t, owners, 1)
}

func TestSocketListenerCloseLeavesSymlinkToItsSocket(t *testing.T) {
	path := socketPath(t)
	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	target := path + ".owned"
	require.NoError(t, os.Rename(path, target))
	require.NoError(t, os.Symlink(target, path))
	before, err := os.Lstat(path)
	require.NoError(t, err)

	require.NoError(t, listener.Close())
	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
}

func TestSocketListenerCloseLeavesOrdinaryReplacement(t *testing.T) {
	path := socketPath(t)
	listener, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte("replacement"), 0o600))

	require.NoError(t, listener.Close())
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "replacement", string(contents))
}
