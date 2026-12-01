//go:build unix

package mcpserver

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByCurrentUser reports whether info's owner is this process's uid.
func ownedByCurrentUser(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(st.Uid) == os.Getuid()
}
