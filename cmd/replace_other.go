//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package cmd

import "errors"

// descriptorNamed finds no path that names a descriptor on this system.
func descriptorNamed(string) (int, bool) { return 0, false }

func writeDescriptor(int, []byte) error { return errors.ErrUnsupported }
