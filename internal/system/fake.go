package system

import (
	"errors"
	"sync"

	"github.com/carloscage2026/quicklaunch/internal/search/apps"
)

// Fake is a Shell for tests: it records the calls it gets, as "launch
// <id>" or "open <path>", and answers with its fields. It is safe for
// concurrent use.
type Fake struct {
	mu    sync.Mutex
	calls []string

	Apps    []apps.App
	AppsErr error
	// Err, when set, is what every action returns.
	Err error
	// Icon is the PNG FileIcon and TypeIcon return, nil for an error.
	Icon []byte
}

var _ Shell = (*Fake)(nil)

func (f *Fake) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// Calls returns the calls made so far.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// InstalledApps returns Apps and AppsErr.
func (f *Fake) InstalledApps() ([]apps.App, error) {
	f.record("installed apps")
	return f.Apps, f.AppsErr
}

// LaunchApp records "launch <id>".
func (f *Fake) LaunchApp(app apps.App) error {
	f.record("launch " + app.ID)
	return f.Err
}

// OpenPath records "open <path>".
func (f *Fake) OpenPath(path string) error {
	f.record("open " + path)
	return f.Err
}

// OpenExternal records "open url <url>".
func (f *Fake) OpenExternal(url string) error {
	f.record("open url " + url)
	return f.Err
}

// ShowItemInFolder records "show <path>".
func (f *Fake) ShowItemInFolder(path string) { f.record("show " + path) }

// TrashItem records "trash <path>".
func (f *Fake) TrashItem(path string) error {
	f.record("trash " + path)
	return f.Err
}

// FileIcon records "file icon <path>" and returns Icon.
func (f *Fake) FileIcon(path string, _ int) ([]byte, error) {
	f.record("file icon " + path)
	return f.icon()
}

// TypeIcon records "type icon <ext>" and returns Icon.
func (f *Fake) TypeIcon(ext string, _ int) ([]byte, error) {
	f.record("type icon " + ext)
	return f.icon()
}

func (f *Fake) icon() ([]byte, error) {
	if f.Icon == nil {
		return nil, errNoIcon
	}
	return f.Icon, nil
}

var errNoIcon = errors.New("system: the fake has no icon")
