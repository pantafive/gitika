// Package testfile helps tests look at files on every system.
package testfile

import (
	"io/fs"
	"runtime"
)

// Mode is what a file or a folder made with these permissions reports. Windows keeps only whether it may be written;
// there a person's own folder is what others cannot open.
func Mode(permissions fs.FileMode) fs.FileMode {
	switch {
	case runtime.GOOS != "windows":
		return permissions
	case permissions&0o100 != 0:
		return 0o777
	default:
		return 0o666
	}
}
