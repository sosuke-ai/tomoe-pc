//go:build !unix

package plugin

import "context"

// LockDir does nothing where there is no flock: callers are then only
// serialized by their own in-process locks.
func LockDir(context.Context, string) (unlock func(), err error) { return func() {}, nil }
