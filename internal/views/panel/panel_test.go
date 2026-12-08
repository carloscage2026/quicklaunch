package panel

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestViewShowsName(t *testing.T) {
	tt := ui.NewTester(View, 680, 420)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("Quicklaunch") {
		t.Errorf("texts %q, want the app's name", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}
