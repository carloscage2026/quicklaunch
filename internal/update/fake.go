package update

import "time"

// Fake is an Updater for tests: it answers with its fields, and records
// what the app asked of it. Its methods run on the test's goroutine.
type Fake struct {
	// Enable is what Enabled reports.
	Enable bool
	// Prereleases are the values SetPrereleases was given, in order, and
	// Checks how many times CheckForUpdates was called.
	Prereleases []bool
	Checks      int
	// Auto and Download are AutomaticChecks and AutomaticDownloads, Last
	// the LastCheck and Available the AvailableVersion.
	Auto, Download bool
	Last           time.Time
	Available      string

	changes []func()
}

var _ Updater = (*Fake)(nil)

// Enabled returns Enable.
func (f *Fake) Enabled() bool { return f.Enable }

// SetPrereleases records on.
func (f *Fake) SetPrereleases(on bool) { f.Prereleases = append(f.Prereleases, on) }

// CheckForUpdates counts the check.
func (f *Fake) CheckForUpdates() { f.Checks++ }

// AutomaticChecks returns Auto.
func (f *Fake) AutomaticChecks() bool { return f.Auto }

// SetAutomaticChecks sets Auto, and tells the change.
func (f *Fake) SetAutomaticChecks(on bool) {
	f.Auto = on
	f.Changed()
}

// AutomaticDownloads returns Download.
func (f *Fake) AutomaticDownloads() bool { return f.Download }

// SetAutomaticDownloads sets Download, and tells the change.
func (f *Fake) SetAutomaticDownloads(on bool) {
	f.Download = on
	f.Changed()
}

// LastCheck returns Last.
func (f *Fake) LastCheck() time.Time { return f.Last }

// AvailableVersion returns Available.
func (f *Fake) AvailableVersion() string { return f.Available }

// OnChange adds fn to the functions Changed calls.
func (f *Fake) OnChange(fn func()) (off func()) {
	f.changes = append(f.changes, fn)
	i := len(f.changes) - 1
	return func() { f.changes[i] = nil }
}

// Changed calls the functions of OnChange, as the updater does after a
// check or a change of the choices.
func (f *Fake) Changed() {
	for _, fn := range f.changes {
		if fn != nil {
			fn()
		}
	}
}
