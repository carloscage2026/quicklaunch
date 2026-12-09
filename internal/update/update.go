// Package update keeps the channel the app updates from: the releases, or
// the betas too, as the user chose in the settings. The updater plugin
// checks for updates and installs them, in its window; the channel tells
// mygo.Updater whether those checks offer the betas, which GitHub marks
// prereleases, before the plugin's first check and whenever the user
// switches.
package update

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

// Updater checks for updates and installs them: the updater plugin, over
// mygo.Updater, which System calls. Its methods run on the main thread.
type Updater interface {
	// Enabled reports whether the app can update itself: it was built
	// with updates, and it can write where it is installed. Development
	// builds cannot.
	Enabled() bool
	// SetPrereleases makes the checks offer prereleases too.
	SetPrereleases(on bool)
	// CheckForUpdates checks as the user asked: the update window shows
	// at once, and says why when the app cannot update itself.
	CheckForUpdates()
	// AutomaticChecks reports whether the app checks in the background,
	// and AutomaticDownloads whether it installs what it finds without
	// asking; their Set methods change them.
	AutomaticChecks() bool
	SetAutomaticChecks(on bool)
	AutomaticDownloads() bool
	SetAutomaticDownloads(on bool)
	// LastCheck returns when the app last checked, the zero time before
	// any check, and AvailableVersion the newer version found, "" for
	// none.
	LastCheck() time.Time
	AvailableVersion() string
	// OnChange calls fn on the main thread after the choices, the last
	// check or the version found changed.
	OnChange(fn func()) (off func())
}

// System is the Updater of the running app. The app must use the updater
// plugin (mygo.Use(updater.Plugin)) before it runs.
type System struct{}

var _ Updater = System{}

// Enabled calls mygo.Updater.Enabled.
func (System) Enabled() bool { return mygo.Updater.Enabled() }

// SetPrereleases calls mygo.Updater.SetPrereleases.
func (System) SetPrereleases(on bool) { mygo.Updater.SetPrereleases(on) }

// CheckForUpdates calls updater.CheckForUpdates.
func (System) CheckForUpdates() { updater.CheckForUpdates() }

// AutomaticChecks calls updater.AutomaticChecks.
func (System) AutomaticChecks() bool { return updater.AutomaticChecks() }

// SetAutomaticChecks calls updater.SetAutomaticChecks.
func (System) SetAutomaticChecks(on bool) { updater.SetAutomaticChecks(on) }

// AutomaticDownloads calls updater.AutomaticDownloads.
func (System) AutomaticDownloads() bool { return updater.AutomaticDownloads() }

// SetAutomaticDownloads calls updater.SetAutomaticDownloads.
func (System) SetAutomaticDownloads(on bool) { updater.SetAutomaticDownloads(on) }

// LastCheck calls updater.LastCheck.
func (System) LastCheck() time.Time { return updater.LastCheck() }

// AvailableVersion calls updater.AvailableVersion.
func (System) AvailableVersion() string { return updater.AvailableVersion() }

// OnChange calls updater.OnChange.
func (System) OnChange(fn func()) (off func()) { return updater.OnChange(fn) }

// Channel is the channel the app updates from: the releases, or the betas
// too. Its methods run on the main thread.
type Channel struct {
	u    Updater
	beta bool
}

// New returns the channel of the betas when beta is set, else of the
// releases, which it tells u at once. Make it before the updater plugin
// first checks, 10 seconds after the app is ready: the app's choice holds
// only while it runs.
func New(u Updater, beta bool) *Channel {
	u.SetPrereleases(beta)
	return &Channel{u: u, beta: beta}
}

// Beta reports whether the app updates to the betas too.
func (c *Channel) Beta() bool { return c.beta }

// Set switches the channel, as the user did in the settings. Back on the
// releases, the app installs no older version: it waits for a release
// newer than the beta it runs.
func (c *Channel) Set(beta bool) {
	if beta == c.beta {
		return
	}
	c.beta = beta
	c.u.SetPrereleases(beta)
}

// Prerelease reports whether version is a prerelease, such as
// 0.2.0-beta.1, which semantic versioning marks with a hyphen before any
// build metadata.
func Prerelease(version string) bool {
	version, _, _ = strings.Cut(version, "+")
	return strings.Contains(version, "-")
}
