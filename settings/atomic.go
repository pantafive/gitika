package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

const maxLinks = 40

func writeAtomically(path string, data []byte) error {
	return WriteAtomically(path, data, fileMode, directoryMode)
}

// WriteAtomically replaces the file by rename, so a crash or a concurrent reader never sees it half-written. A path
// that is a symlink, as dotfile managers leave, has its target replaced and stays a link. An existing file keeps its
// permissions; a new one gets mode, in a directory created with directoryMode.
func WriteAtomically(path string, data []byte, mode, directoryMode fs.FileMode) (err error) {
	target, err := linkTarget(path)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(target); statErr == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return fmt.Errorf("stat: %w", statErr)
	}
	directory := filepath.Dir(target)
	if err := os.MkdirAll(directory, directoryMode); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(target)+"-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer func() {
		// After a successful rename the temporary name is already gone.
		if removeErr := os.Remove(temporary.Name()); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove temporary file: %w", removeErr))
		}
	}()
	if _, err := temporary.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write: %w", err), temporary.Close())
	}
	// Without the sync, a crash soon after the rename can leave the new name on an empty file.
	if err := temporary.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync: %w", err), temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	if err := os.Chmod(temporary.Name(), mode); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}
	if err := os.Rename(temporary.Name(), target); err != nil {
		return fmt.Errorf("replace: %w", err)
	}
	return syncDirectory(directory)
}

// Follows the path's own links, not its directories', to the file they end at, which need not exist yet.
func linkTarget(path string) (string, error) {
	for range maxLinks {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", fmt.Errorf("stat: %w", err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return path, nil
		}
		link, err := os.Readlink(path)
		if err != nil {
			return "", fmt.Errorf("read link: %w", err)
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		path = link
	}
	return "", fmt.Errorf("more than %d links to follow from %s", maxLinks, path)
}

// The rename is durable only once the directory is synced too. Windows, and some file systems elsewhere, cannot
// sync a directory; there the file is in place all the same.
func syncDirectory(directory string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := os.Open(directory) //nolint:gosec // the directory of a file this app writes, opened only to sync it
	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}
	if err := handle.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return errors.Join(fmt.Errorf("sync directory: %w", err), handle.Close())
	}
	if err := handle.Close(); err != nil {
		return fmt.Errorf("close directory: %w", err)
	}
	return nil
}
