//go:build !unix

package publish

// lockDir does nothing where there is no flock: pushes are then only
// serialized within one process.
func lockDir(string) (unlock func(), err error) { return func() {}, nil }
