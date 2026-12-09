package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/commands"
)

var fixed = func() time.Time { return time.Date(2026, 5, 1, 9, 30, 0, 0, time.UTC) }

// defaults are the settings of a new file.
func defaults() Settings { return Settings{Commands: commands.Defaults()} }

func TestDefaultsWithoutFile(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "settings.json"), fixed)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); !got.Equal(defaults()) {
		t.Errorf("defaults = %+v", got)
	}
}

func TestCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, _ := Open(path, fixed)
	ql := commands.Command{Keyword: "ql", Name: "Projects", Kind: commands.Open, Target: "/Users/ada/Projects"}
	if err := s.Update(func(v *Settings) { v.Commands = append(v.Commands, ql) }); err != nil {
		t.Fatal(err)
	}
	again, _ := Open(path, fixed)
	got := again.Get().Commands
	if len(got) != len(commands.Defaults())+1 || !got[len(got)-1].Equal(ql) {
		t.Errorf("commands read back %+v", got)
	}
	// Emptied, the list stays empty: the defaults do not come back.
	if err := again.Update(func(v *Settings) { v.Commands = nil }); err != nil {
		t.Fatal(err)
	}
	third, _ := Open(path, fixed)
	if got := third.Get().Commands; got == nil || len(got) != 0 {
		t.Errorf("an emptied list read back as %+v", got)
	}
	// A file from before commands gets the defaults.
	old := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(old, []byte(`{"schemaVersion": 1, "hotkey": "Alt+Space"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fromBefore, _ := Open(old, fixed)
	if got := fromBefore.Get().Commands; len(got) != len(commands.Defaults()) {
		t.Errorf("a file without commands has %+v", got)
	}
}

func TestUpdateWritesAndReadsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dir", "settings.json")
	s, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	var told []Settings
	s.OnChange(func(v Settings) { told = append(told, v) })
	err = s.Update(func(v *Settings) {
		v.Hotkey = "Ctrl+Alt+Space"
		v.Index.Roots = append(v.Index.Roots, "/Users/ada/Work")
		v.Index.Hidden = true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].Hotkey != "Ctrl+Alt+Space" {
		t.Errorf("listeners told %+v", told)
	}
	// The same again changes nothing, and tells no one.
	if err := s.Update(func(v *Settings) { v.Hotkey = "Ctrl+Alt+Space" }); err != nil || len(told) != 1 {
		t.Errorf("a no-op update: %v, told %d times", err, len(told))
	}

	again, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get(); got.Hotkey != "Ctrl+Alt+Space" || !got.Index.Hidden || len(got.Index.Roots) != 1 {
		t.Errorf("read back %+v", got)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"schemaVersion": 1`) {
		t.Errorf("file %s", data)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("mode %v", info.Mode().Perm())
	}
}

// TestNTFSSetting checks that the setting that lets the app ask for
// administrator rights is kept and changes the settings, and that it is
// not in a file while off: settings from before it are read as they were,
// and what is written is read by an older app without a key it does not know.
func TestNTFSSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get().Index.NTFS {
		t.Fatal("the setting is on in a new file")
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "ntfs") {
		t.Errorf("a file with the setting off names it: %s", data)
	}
	var told int
	s.OnChange(func(Settings) { told++ })
	if err := s.Update(func(v *Settings) { v.Index.NTFS = true }); err != nil || told != 1 {
		t.Fatalf("turning it on: %v, told %d times", err, told)
	}
	if err := s.Update(func(v *Settings) { v.Index.NTFS = true }); err != nil || told != 1 {
		t.Errorf("turning it on again: %v, told %d times", err, told)
	}
	again, err := Open(path, fixed)
	if err != nil || !again.Get().Index.NTFS {
		t.Fatalf("read back: %v, %+v", err, again.Get().Index)
	}
	if err := s.Update(func(v *Settings) { v.Index.NTFS = false }); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "ntfs") {
		t.Errorf("a file with the setting turned off names it: %s", data)
	}
	if (Index{NTFS: true}).Equal(Index{}) {
		t.Error("Equal ignores the setting")
	}
	if got := (Settings{Index: Index{NTFS: true}}).Clone(); !got.Index.NTFS {
		t.Error("Clone drops the setting")
	}
}

func TestAccessAndOnboarded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got.Access != "" || got.Onboarded {
		t.Errorf("a new file: access %q, onboarded %v; want neither chosen", got.Access, got.Onboarded)
	}
	var told int
	s.OnChange(func(Settings) { told++ })
	if err := s.Update(func(v *Settings) { v.Access = AccessFolders }); err != nil || told != 1 {
		t.Fatalf("changing the access: %v, told %d times", err, told)
	}
	if err := s.Update(func(v *Settings) { v.Onboarded = true }); err != nil || told != 2 {
		t.Fatalf("onboarding: %v, told %d times", err, told)
	}
	if err := s.Update(func(v *Settings) { v.LastRunVersion = "0.2.0" }); err != nil || told != 3 {
		t.Fatalf("noting the version: %v, told %d times", err, told)
	}
	again, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get(); got.Access != AccessFolders || !got.Onboarded || got.LastRunVersion != "0.2.0" {
		t.Errorf("read back access %q, onboarded %v, version %q", got.Access, got.Onboarded, got.LastRunVersion)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`"access": "folders"`, `"onboarded": true`, `"lastRunVersion": "0.2.0"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("file %s, want %s", data, want)
		}
	}
}

func TestBeta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get().Beta {
		t.Error("a new file updates to the betas")
	}
	var told []bool
	s.OnChange(func(v Settings) { told = append(told, v.Beta) })
	if err := s.Update(func(v *Settings) { v.Beta = true }); err != nil || !slices.Equal(told, []bool{true}) {
		t.Fatalf("turning the betas on: %v, told %v", err, told)
	}
	again, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Get().Beta {
		t.Error("the betas were not read back")
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"beta": true`) {
		t.Errorf("file %s", data)
	}
}

func TestGetReturnsCopies(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "settings.json"), fixed)
	if err := s.Update(func(v *Settings) { v.Index.Exclude = []string{"/a"} }); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	got.Index.Exclude[0] = "/changed"
	if s.Get().Index.Exclude[0] != "/a" {
		t.Error("changing what Get returned changed the store")
	}
}

func TestCorruptFileIsSetAside(t *testing.T) {
	for name, content := range map[string]string{
		"not json":          "{hotkey: ",
		"not an object":     "[1, 2]",
		"null":              "null",
		"wrong type":        `{"hotkey": 3}`,
		"bad schemaVersion": `{"schemaVersion": "x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(path, fixed)
			if err != nil {
				t.Fatal(err)
			}
			if !s.Get().Equal(defaults()) {
				t.Errorf("settings %+v, want the defaults", s.Get())
			}
			kept, err := os.ReadFile(path + ".bad-20260501T093000Z")
			if err != nil || string(kept) != content {
				t.Errorf("the bad file was not kept: %q, %v", kept, err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the bad file is still at its path: %v", err)
			}
		})
	}
}

func TestUnknownKeysAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	newer := `{"schemaVersion": 7, "hotkey": "Alt+Space", "beta": true, "future": {"x": [1, 2]}}`
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get().Hotkey != "Alt+Space" {
		t.Errorf("hotkey %q", s.Get().Hotkey)
	}
	if err := s.Update(func(v *Settings) { v.TerminalApp = "iTerm" }); err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	if string(keys["beta"]) != "true" || string(keys["future"]) == "" || string(keys["terminalApp"]) != `"iTerm"` {
		t.Errorf("file after an update: %s", data)
	}
}

func TestFileWithoutVersionMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"hotkey": "Ctrl+Space"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, fixed)
	if err != nil || s.Get().Hotkey != "Ctrl+Space" {
		t.Errorf("a version 0 file: %+v, %v", s.Get(), err)
	}
}

func TestFailedWriteKeepsSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	s, _ := Open(path, fixed)
	if err := os.Mkdir(path, 0o755); err != nil { // a folder where the file goes
		t.Fatal(err)
	}
	if err := s.Update(func(v *Settings) { v.Hotkey = "Alt+Space" }); err == nil {
		t.Fatal("an update whose write failed succeeded")
	}
	if s.Get().Hotkey != "" {
		t.Errorf("settings changed though the write failed: %+v", s.Get())
	}
}
