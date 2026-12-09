package permissions

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestProtected(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"Users", "ada")
	want := []string{filepath.Join(home, "Desktop"), filepath.Join(home, "Documents"), filepath.Join(home, "Downloads")}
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
