//go:build !unix

package cmd

import "io/fs"

// sameOwner is true here, where a new file takes its access from its directory.
func sameOwner(_, _ fs.FileInfo) bool { return true }
