//go:build !windows

package ntfs

import "context"

// NewProvider returns the Provider of this system's volumes: on others
// than Windows there is no NTFS volume to read the way this package does,
// so every volume is unavailable and the index keeps to walking folders.
func NewProvider() Provider { return unavailable{} }

type unavailable struct{}

func (unavailable) Open(context.Context, string, bool) (Source, error) {
	return nil, ErrUnavailable
}
