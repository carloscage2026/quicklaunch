//go:build !windows

package ntfs

import (
	"context"
	"errors"
	"testing"
)

func TestProviderIsUnavailableElsewhere(t *testing.T) {
	for _, elevate := range []bool{false, true} {
		src, err := NewProvider().Open(context.Background(), `C:\`, elevate)
		if src != nil || !errors.Is(err, ErrUnavailable) {
			t.Errorf("Open(mayElevate %v) = %v, %v, want ErrUnavailable", elevate, src, err)
		}
	}
}
