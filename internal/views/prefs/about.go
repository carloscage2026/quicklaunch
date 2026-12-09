package prefs

import (
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/locales"
)

// Where the project lives, which the About page links to.
const (
	homeURL     = "https://github.com/carloscage2026/quicklaunch"
	releasesURL = homeURL + "/releases"
	issuesURL   = homeURL + "/issues"
)

func (p *Prefs) aboutPage() {
	ui.Column().Style(section).Children(func() {
		ui.Text("Quicklaunch").Style(welcomeTitle) // the app's name, in every language
		if p.deps.Dev {
			ui.Text(locales.AboutDevBuild()).Style(note)
		} else {
			ui.Text(locales.AboutVersion(p.deps.Version)).Style(note)
		}
	})
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.AboutTagline)
		ui.Text(locales.AboutLicense).Style(note)
	})
	ui.Row().Style(buttons).Children(func() {
		ui.Button(locales.AboutWebsite).OnClick(func() { p.ctx.OpenURL(homeURL) })
		ui.Button(locales.AboutReleaseNotes).OnClick(func() { p.ctx.OpenURL(releasesURL) })
		ui.Button(locales.AboutReportIssue).OnClick(func() { p.ctx.OpenURL(issuesURL) })
	})
}
