package prefs

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/update"
	"github.com/carloscage2026/quicklaunch/locales"
)

// updates is the state of the Updates page: what the updater keeps, read
// again as it tells it changed, and the channel the user chose.
type updates struct {
	auto     *ui.Signal[bool]
	download *ui.Signal[bool]
	last     *ui.Signal[time.Time]
	found    *ui.Signal[string]
	beta     *ui.Signal[bool]
}

func newUpdates(u update.Updater, beta bool) *updates {
	return &updates{
		auto:     ui.NewSignal(u.AutomaticChecks()),
		download: ui.NewSignal(u.AutomaticDownloads()),
		last:     ui.NewSignalFunc(u.LastCheck(), time.Time.Equal),
		found:    ui.NewSignal(u.AvailableVersion()),
		beta:     ui.NewSignal(beta),
	}
}

// refreshUpdates reads again what the updater keeps, as it changed: after
// a check, or the user's answer in its window.
func (p *Prefs) refreshUpdates() {
	u := p.deps.Updates
	p.up.auto.Set(u.AutomaticChecks())
	p.up.download.Set(u.AutomaticDownloads())
	p.up.last.Set(u.LastCheck())
	p.up.found.Set(u.AvailableVersion())
}

func (p *Prefs) updatesPage() {
	u := p.deps.Updates
	ui.Column().Style(section).Children(func() {
		if p.deps.Dev {
			ui.Text(locales.SettingsDevBuild()).Style(heading)
		} else {
			ui.Text(locales.SettingsVersion(p.deps.Version)).Style(heading)
		}
		ui.Text(func() string {
			switch {
			case p.up.found.Get() != "":
				return locales.SettingsUpdateAvailable(p.up.found.Get())
			case p.up.last.Get().IsZero():
				return locales.SettingsNeverChecked()
			}
			return locales.SettingsLastCheck(p.up.last.Get())
		}).Style(note)
		// Whether the app can update itself holds while it runs.
		switch {
		case u.Enabled():
		case p.deps.Dev:
			ui.Text(locales.SettingsUpdatesDev()).Style(note)
		default:
			ui.Text(locales.SettingsUpdatesUnavailable()).Style(note)
		}
		ui.Row().Style(buttons).Children(func() {
			// The update window says why when the app cannot update.
			ui.Button(locales.SettingsCheckForUpdates).OnClick(u.CheckForUpdates)
		})
	})
	ui.Column().Style(section).Children(func() {
		ui.Switch(p.up.auto, locales.SettingsAutoCheck())
		ui.Switch(p.up.download, locales.SettingsAutoDownload()).Disabled(func() bool { return !p.up.auto.Get() })
	})
	ui.Watch(p.up.auto.Get, func(on, _ bool) {
		if on != u.AutomaticChecks() {
			u.SetAutomaticChecks(on)
		}
	})
	ui.Watch(p.up.download.Get, func(on, _ bool) {
		if on != u.AutomaticDownloads() {
			u.SetAutomaticDownloads(on)
		}
	})
	ui.Column().Style(section).Children(func() {
		ui.Switch(p.up.beta, locales.SettingsBeta())
		ui.Text(locales.SettingsBetaHint).Style(note)
		// Back on the releases while a beta runs: no older version comes.
		ui.Show(func() bool { return !p.up.beta.Get() && update.Prerelease(p.deps.Version) }, func() {
			ui.Text(locales.SettingsBetaOff(p.deps.Version)).Style(note, s.TextColor(s.Palette.Warning))
		})
	})
	ui.Watch(p.up.beta.Get, func(on, _ bool) {
		if on != p.deps.Settings.Get().Beta {
			p.update(func(v *settings.Settings) { v.Beta = on })
		}
	})
}
