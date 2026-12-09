//go:build windows

package ntfs

import (
	"context"
	"fmt"

	"golang.org/x/sys/windows"
)

// NewProvider returns the Provider of this system's volumes. A process that
// runs with administrator rights reads the volume of a fixed drive itself;
// any other cannot open one, and its volumes are unavailable.
func NewProvider() Provider { return direct{} }

type direct struct{}

func (direct) Open(ctx context.Context, root string, _ bool) (Source, error) {
	if !isDriveRoot(root) {
		return nil, fmt.Errorf("%w: not the root of a drive", ErrUnavailable)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Only the drives the index lists by default: a disk of the computer. A
	// removable or network drive has none of its own journal worth reading.
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return nil, fmt.Errorf("%w: not a fixed drive", ErrUnavailable)
	}
	if !IsElevated() {
		return nil, ErrNeedsElevation
	}
	dev, err := OpenDevice(root, windows.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	return NewSource(dev)
}
