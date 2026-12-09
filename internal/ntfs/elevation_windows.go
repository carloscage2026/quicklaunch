//go:build windows

package ntfs

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
)

// The values of TOKEN_ELEVATION_TYPE.
const (
	// ElevationDefault is the token of a user who cannot elevate: the
	// account is a standard user, or UAC is off and every process has the
	// rights of its account, an administrator's included.
	ElevationDefault uint32 = 1
	// ElevationFull is the token of an elevated process.
	ElevationFull uint32 = 2
	// ElevationLimited is the filtered token of an administrator who has
	// not elevated: the one a prompt can raise.
	ElevationLimited uint32 = 3
)

// IsElevated reports whether the process runs with administrator rights, as
// a user of the Administrators group who accepted the prompt of UAC, or one
// who has it off.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ElevationType returns the TOKEN_ELEVATION_TYPE of the process.
func ElevationType() (uint32, error) {
	var b [4]byte
	var n uint32
	if err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType, &b[0], uint32(len(b)), &n); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}
