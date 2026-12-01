//go:build !unix

package mcpserver

import "io/fs"

// ownedByCurrentUser cannot check ownership off Unix; the mode checks in
// checkParentDir still apply.
func ownedByCurrentUser(fs.FileInfo) bool { return true }
