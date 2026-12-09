// Package settings keeps what the user chose in settings.json, in the
// app's data folder: the hotkey, the terminal, what the index covers and
// how it reads the folders macOS protects, the keywords, and whether the
// app updates to the betas.
// The file is written atomically; one that cannot be read is set aside
// and the defaults used, and keys it holds that this version does not
// know, written by a newer one, are kept.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/fsutil"
)

// Version is the schema of settings.json this version writes.
const Version = 1

// HotkeyNone is the hotkey of a user who turned it off: the panel opens
// from the tray alone.
const HotkeyNone = "none"

// Settings are the user's choices. The zero value is the defaults.
type Settings struct {
	// Hotkey is the global shortcut that shows the panel, as an
	// accelerator ("Alt+Shift+Space"), "" for the platform's default with
	// its fallbacks, HotkeyNone for none.
	Hotkey string `json:"hotkey,omitempty"`
	// TerminalApp is the terminal opened on macOS, by name ("Terminal" when
	// empty).
	TerminalApp string `json:"terminalApp,omitempty"`
	// Index says what the file index covers beyond its defaults.
	Index Index `json:"index"`
	// Commands are the keywords: web searches and the user's commands.
	// A file without them, as a new one, has commands.Defaults; one the
	// user emptied keeps none.
	Commands []commands.Command `json:"commands"`
	// Access is how the app reads the folders macOS protects, "" until
	// the user chooses, which is as AccessNone.
	Access Access `json:"access,omitempty"`
	// Onboarded is set once the user has seen the welcome window.
	Onboarded bool `json:"onboarded,omitempty"`
	// LastRunVersion is the version of the app that ran last, which tells
	// the first launch after an update.
	LastRunVersion string `json:"lastRunVersion,omitempty"`
	// Beta has the app update to the betas too, which GitHub marks
	// prereleases.
	Beta bool `json:"beta,omitempty"`
}

// Access is how the app reads the folders macOS keeps from apps until the
// user allows each: Desktop, Documents, Downloads and external drives.
type Access string

// The ways of reading them.
const (
	// AccessFull reads them with Full Disk Access, which the user gives
	// the app in System Settings. Without it, they are as with AccessNone.
	AccessFull Access = "full"
	// AccessFolders reads them, which has macOS ask the user about each
	// the first time.
	AccessFolders Access = "folders"
	// AccessNone never reads them: the index keeps their names alone.
	AccessNone Access = "none"
)

// Index is what the user changed of what the file index covers.
type Index struct {
	// Roots are folders added to the default roots, and RemovedRoots
	// default roots taken away.
	Roots        []string `json:"roots,omitempty"`
	RemovedRoots []string `json:"removedRoots,omitempty"`
	// Exclude are folders left out, beyond the defaults.
	Exclude []string `json:"exclude,omitempty"`
	// Hidden indexes hidden files and folders too.
	Hidden bool `json:"hidden,omitempty"`
	// NTFS lets the app ask for administrator rights, on Windows, to list
	// the drives from their file tables and follow them by their journals,
	// which is fast. It is a field of its own that is left out when off, so
	// settings files that never had it are read as they were.
	NTFS bool `json:"ntfs,omitempty"`
}

// Clone returns a copy of s that shares no slice with it.
func (s Settings) Clone() Settings {
	s.Index.Roots = slices.Clone(s.Index.Roots)
	s.Index.RemovedRoots = slices.Clone(s.Index.RemovedRoots)
	s.Index.Exclude = slices.Clone(s.Index.Exclude)
	if s.Commands != nil {
		cmds := make([]commands.Command, len(s.Commands))
		for i, c := range s.Commands {
			cmds[i] = c.Clone()
		}
		s.Commands = cmds
	}
	return s
}

// Equal reports whether two settings of the index are the same.
func (x Index) Equal(o Index) bool {
	return x.Hidden == o.Hidden && x.NTFS == o.NTFS && slices.Equal(x.Roots, o.Roots) &&
		slices.Equal(x.RemovedRoots, o.RemovedRoots) && slices.Equal(x.Exclude, o.Exclude)
}

// Equal reports whether two settings are the same.
func (s Settings) Equal(o Settings) bool {
	return s.Hotkey == o.Hotkey && s.TerminalApp == o.TerminalApp && s.Index.Equal(o.Index) &&
		slices.EqualFunc(s.Commands, o.Commands, commands.Command.Equal) && s.Access == o.Access &&
		s.Onboarded == o.Onboarded && s.LastRunVersion == o.LastRunVersion && s.Beta == o.Beta
}

// migrations turn the file of a schema into the next one's: migrations[v]
// takes version v to v+1, on the file's keys. Version 0 is a file without
// a schemaVersion, which holds what version 1 does.
var migrations = []func(map[string]json.RawMessage) error{
	0: func(map[string]json.RawMessage) error { return nil },
}

// Store reads and writes the settings file. Its methods are safe for
// concurrent use.
type Store struct {
	path string
	now  func() time.Time

	mu  sync.Mutex
	cur Settings
	// extra are the keys of the file that Settings does not know, kept as
	// they were.
	extra map[string]json.RawMessage
	subs  []func(Settings)
}

// Open reads the settings at path. A missing file gives the defaults. A
// file that cannot be read as settings is renamed to
// settings.json.bad-<time>, so the user's choices are not lost to a bug,
// and the defaults are used. now tells the time, for those names.
func Open(path string, now func() time.Time) (*Store, error) {
	s := &Store{path: path, now: now, extra: map[string]json.RawMessage{}}
	s.cur.Commands = commands.Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	cur, extra, err := decode(data)
	if err != nil {
		bad := fmt.Sprintf("%s.bad-%s", path, now().UTC().Format("20060102T150405Z"))
		if renameErr := os.Rename(path, bad); renameErr != nil {
			return nil, fmt.Errorf("settings: %w, and setting the file aside failed: %w", err, renameErr)
		}
		slog.Warn("settings file unreadable, set aside, using the defaults", "kept", filepath.Base(bad), "err", err)
		return s, nil
	}
	s.cur, s.extra = cur, extra
	return s, nil
}

// decode reads a settings file, migrating it to Version.
func decode(data []byte) (Settings, map[string]json.RawMessage, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return Settings{}, nil, err
	}
	if keys == nil {
		return Settings{}, nil, errors.New("settings: the file holds no object")
	}
	_, hasCommands := keys["commands"]
	version := 0
	if raw, ok := keys["schemaVersion"]; ok {
		if err := json.Unmarshal(raw, &version); err != nil || version < 0 {
			return Settings{}, nil, fmt.Errorf("settings: schemaVersion %s", raw)
		}
	}
	for v := version; v < Version; v++ {
		if err := migrations[v](keys); err != nil {
			return Settings{}, nil, fmt.Errorf("settings: migrating from version %d: %w", v, err)
		}
	}
	if version > Version {
		slog.Warn("settings written by a newer version, keeping what this one does not know", "schemaVersion", version)
	}
	delete(keys, "schemaVersion")
	known, _ := json.Marshal(keys) // re-marshaling what was unmarshaled cannot fail
	var s Settings
	dec := json.NewDecoder(bytes.NewReader(known))
	if err := dec.Decode(&s); err != nil {
		return Settings{}, nil, err
	}
	switch {
	case !hasCommands:
		s.Commands = commands.Defaults() // a file from before commands
	case s.Commands == nil:
		s.Commands = []commands.Command{} // null: the user keeps none
	}
	// What Settings knows is written from it; the rest is kept as it is.
	for _, k := range []string{"hotkey", "terminalApp", "index", "commands", "access", "onboarded", "lastRunVersion", "beta"} {
		delete(keys, k)
	}
	return s, keys, nil
}

// Get returns the settings.
func (s *Store) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur.Clone()
}

// Update changes the settings with fn, writes them, and tells the
// listeners when they changed. When the write fails, the settings stay as
// they were.
func (s *Store) Update(fn func(*Settings)) error {
	s.mu.Lock()
	next := s.cur.Clone()
	fn(&next)
	if next.Equal(s.cur) {
		s.mu.Unlock()
		return nil
	}
	if err := s.writeLocked(next); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cur = next
	subs := slices.Clone(s.subs)
	s.mu.Unlock()
	for _, f := range subs {
		f(next.Clone())
	}
	return nil
}

func (s *Store) writeLocked(next Settings) error {
	keys := map[string]json.RawMessage{}
	for k, v := range s.extra {
		keys[k] = v
	}
	known, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(known, &fields); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	for k, v := range fields {
		keys[k] = v
	}
	keys["schemaVersion"] = json.RawMessage(fmt.Sprint(Version))
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return fsutil.WriteFile(s.path, append(data, '\n'), 0o600)
}

// OnChange calls fn with the settings after each Update that changed
// them, on the goroutine that called Update.
func (s *Store) OnChange(fn func(Settings)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = append(s.subs, fn)
}
