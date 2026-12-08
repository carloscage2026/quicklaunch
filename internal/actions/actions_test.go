package actions

import (
	"errors"
	"slices"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

func TestOpen(t *testing.T) {
	shell := &system.Fake{}
	r := Runner{Shell: shell}
	for _, res := range []search.Result{
		{Kind: search.KindApp, Title: "Safari", AppID: "com.apple.Safari", Path: "/Applications/Safari.app"},
		{Kind: search.KindFolder, Path: "/Users/ada/Documents"},
		{Kind: search.KindFile, Path: "/Users/ada/a.txt"},
	} {
		if err := r.Open(res); err != nil {
			t.Errorf("Open(%+v) = %v", res, err)
		}
	}
	want := []string{"launch com.apple.Safari", "open /Users/ada/Documents", "open /Users/ada/a.txt"}
	if got := shell.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if err := r.Open(search.Result{Kind: search.KindFile}); !errors.Is(err, ErrNoPath) {
		t.Errorf("Open without a path = %v", err)
	}
	if err := r.Open(search.Result{}); err == nil {
		t.Error("Open of a result without a kind succeeded")
	}
	shell.Err = errors.New("denied")
	if err := r.Open(search.Result{Kind: search.KindFile, Path: "/x"}); !errors.Is(err, shell.Err) {
		t.Errorf("Open's error = %v, want the shell's", err)
	}
}
