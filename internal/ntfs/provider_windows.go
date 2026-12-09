//go:build windows

package ntfs

import (
	"context"
	"fmt"

	"golang.org/x/sys/windows"
)

// NewProvider returns the Provider of this system's volumes. A process that
// runs with administrator rights reads the volume of a fixed drive itself. One
// that does not, but belongs to an administrator, and was told it may ask,
// starts the helper, which has the system ask the user once, and reads the
// volumes through it. Any other cannot read a volume, and its volumes are
// unavailable.
func NewProvider() Provider { return &provider{} }

type provider struct {
	gate gate[*helper]
}

// Reset forgets a No, or a failure of the helper: the setting that lets the
// app ask was turned on again.
func (p *provider) Reset() { p.gate.forget() }

func (p *provider) Open(ctx context.Context, root string, mayElevate bool) (Source, error) {
	if !isDriveRoot(root) {
		return nil, fmt.Errorf("%w: not the root of a drive", ErrUnavailable)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rp, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	// Only the drives the index lists by default: a disk of the computer. A
	// removable or network drive has none of its own journal worth reading.
	if windows.GetDriveType(rp) != windows.DRIVE_FIXED {
		return nil, fmt.Errorf("%w: not a fixed drive", ErrUnavailable)
	}

	if IsElevated() {
		dev, err := OpenDevice(root, windows.GENERIC_READ)
		if err != nil {
			return nil, err
		}
		return NewSource(dev)
	}

	// A prompt for the credentials of another account is no prompt for this
	// user's own rights: the files and the rights the helper would have are not
	// the user's.
	if kind, err := ElevationType(); mayElevate && err == nil && kind == ElevationDefault {
		return nil, ErrStandardUser
	}
	h, err := p.gate.get(ctx, mayElevate, launchHelper, (*helper).status, (*helper).close)
	if err != nil {
		return nil, err
	}
	return NewRemote(h.dial, h.args.secret, upper(root[0])), nil
}

// upper returns the upper case of a drive letter.
func upper(c byte) byte {
	if 'a' <= c && c <= 'z' {
		return c - 'a' + 'A'
	}
	return c
}
