package update

import (
	"slices"
	"testing"
)

func TestChannel(t *testing.T) {
	// The channel is told before anything else: the plugin's first check
	// must see it.
	f := &Fake{}
	c := New(f, true)
	if !slices.Equal(f.Prereleases, []bool{true}) || !c.Beta() {
		t.Fatalf("at launch: prereleases %v, beta %v", f.Prereleases, c.Beta())
	}
	c.Set(true) // the same: nothing to tell
	c.Set(false)
	c.Set(false)
	c.Set(true)
	if want := []bool{true, false, true}; !slices.Equal(f.Prereleases, want) {
		t.Errorf("prereleases %v, want %v", f.Prereleases, want)
	}

	off := New(&Fake{}, false)
	if off.Beta() {
		t.Error("the releases' channel reports the betas'")
	}
}

func TestChannelOfDevelopmentBuild(t *testing.T) {
	// A development build cannot update, but keeps the user's channel for
	// the builds that can.
	f := &Fake{Enable: false}
	c := New(f, true)
	c.Set(false)
	if want := []bool{true, false}; !slices.Equal(f.Prereleases, want) || f.Checks != 0 {
		t.Errorf("prereleases %v, checks %d", f.Prereleases, f.Checks)
	}
}

func TestPrerelease(t *testing.T) {
	for _, tc := range []struct {
		version string
		want    bool
	}{
		{"0.2.0-beta.1", true},
		{"1.0.0-rc.1+build.5", true},
		{"0.2.0", false},
		{"1.0.0+build-5", false}, // a hyphen of the build metadata
		{"", false},
	} {
		if got := Prerelease(tc.version); got != tc.want {
			t.Errorf("Prerelease(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}
