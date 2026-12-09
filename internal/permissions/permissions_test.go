package permissions

import (
	"slices"
	"testing"
)

func TestProtected(t *testing.T) {
	home := "/Users/ada"
	want := []string{"/Users/ada/Desktop", "/Users/ada/Documents", "/Users/ada/Downloads"}
	if got := Protected("darwin", home); !slices.Equal(got, want) {
		t.Errorf("Protected(darwin) = %q, want %q", got, want)
	}
	if got := Protected("windows", home); got != nil {
		t.Errorf("Protected(windows) = %q, want none", got)
	}
	if got := Protected("darwin", ""); got != nil {
		t.Errorf("Protected without a home = %q", got)
	}
}
