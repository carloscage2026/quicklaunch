// Package panel is the search panel that the global hotkey shows over every
// app: a search field, the results of what it holds, and a footer with the
// keys.
package panel

import (
	"context"
	"log/slog"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
	"github.com/carloscage2026/quicklaunch/locales"
)

// Deps are what the panel needs from the rest of the app.
type Deps struct {
	// Search returns the results of a query, best first. It runs on a
	// goroutine of its own and must stop soon once ctx is done.
	Search func(ctx context.Context, query string) ([]search.Result, error)
	// Open runs a result's default action: it launches an app, or opens a
	// file or a folder.
	Open func(r search.Result) error
	// Act runs the other actions of a result: Reveal, Terminal and Trash.
	// The panel copies paths itself.
	Act func(id actions.ID, r search.Result) error
	// Changed, when set, is told the path of a file the panel moved to the
	// trash, for the index to drop it.
	Changed func(path string)
	// Used, when set, is told of each result the user opened or acted on,
	// to rank it higher the next times; ToggleFavorite keeps a result as
	// a favorite, or takes it out, and reports which.
	Used           func(r search.Result)
	ToggleFavorite func(r search.Result) bool
	// Hide hides the panel.
	Hide func()
	// OpenSettings opens the settings window.
	OpenSettings func()
	// AllowAccess gives the app what the banner says it lacks, from the
	// banner's button: Full Disk Access, which the user gives in System
	// Settings, or the protected folders held after an update.
	AllowAccess func()
	// GOOS is the system whose actions and names the panel shows.
	GOOS string
	// Icon returns a result's icon, nil for none. It runs on the main
	// thread as rows show, and should keep what it drew.
	Icon func(r search.Result) *ui.Bitmap
}

// Panel is the state of the search panel, in signals the view follows. Its
// methods run on the main thread.
type Panel struct {
	deps Deps
	// Query is what the search field holds.
	Query *ui.Signal[string]
	// Hotkey is the global shortcut that shows the panel, as an
	// accelerator ("Alt+Shift+Space"), for the footer.
	Hotkey *ui.Signal[string]
	// Loading is set while the installed apps are listed the first time.
	Loading *ui.Signal[bool]
	// Indexing is how many files and folders the index's scan found so
	// far, -1 while it is not scanning.
	Indexing *ui.Signal[int]
	// Banner is what the banner over the results asks of the user.
	Banner *ui.Signal[Banner]

	// gen changes when what the results come from does, as when the apps
	// are listed again: the results are searched again.
	gen    *ui.Signal[int]
	chosen *ui.Signal[string] // the ID of the result Enter opens

	// The actions menu of the chosen result, and the alert that asks
	// before moving a result to the trash.
	menuOpen    *ui.Signal[bool]
	menuChosen  *ui.Signal[actions.ID]
	trashOpen   *ui.Signal[bool]
	trashTarget *ui.Signal[search.Result]

	// Made by View.
	ctx     *ui.Context
	results *ui.Async[[]search.Result]
	input   ui.Element
	list    *ui.ListElement[search.Result, string]
}

// New returns the panel's state, with an empty query.
func New(deps Deps) *Panel {
	return &Panel{
		deps:     deps,
		Query:    ui.NewSignal(""),
		Hotkey:   ui.NewSignal(""),
		Loading:  ui.NewSignal(false),
		Indexing: ui.NewSignal(-1),
		Banner:   ui.NewSignal(NoBanner),
		gen:      ui.NewSignal(0),
		chosen:   ui.NewSignal(""),

		menuOpen:    ui.NewSignal(false),
		menuChosen:  ui.NewSignal(actions.ID("")),
		trashOpen:   ui.NewSignal(false),
		trashTarget: ui.NewSignal(search.Result{}),
	}
}

// Banner is what the banner over the results asks of the user, on macOS.
type Banner int

const (
	// NoBanner shows none.
	NoBanner Banner = iota
	// NoFullDisk says the app lacks the Full Disk Access the user chose,
	// as when they took it away in System Settings.
	NoFullDisk
	// FoldersHeld says the app was updated and reads the protected
	// folders again once the user allows it: macOS may ask about each.
	FoldersHeld
)

// Refresh searches the query again, as when the apps or the files the
// results come from changed.
func (p *Panel) Refresh() { p.gen.Update(func(n int) int { return n + 1 }) }

// Reset empties the search field and gives it the keyboard, and closes
// the actions menu, as the panel shows.
func (p *Panel) Reset() {
	p.menuOpen.Set(false)
	p.trashOpen.Set(false)
	p.Query.Set("")
	p.input.Focus()
}

var searchIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="10.5" cy="10.5" r="6.5"/><path d="M15.5 15.5 20 20"/></svg>`))

var (
	searchRow = s.Of(s.Direction(s.Horizontal), s.Padding(16, 18), s.Gap(12), s.Align(s.Center))
	glass     = s.Of(s.FontSize(20), s.TextColor(s.Palette.TextMuted))
	field     = s.Of(s.Grow(1), s.FontSize(22), s.Background(s.Transparent), s.BorderColor(s.Transparent),
		s.Focused(s.BorderColor(s.Transparent)))
	resultsBox = s.Of(s.Grow(1), s.Height(0))
	list       = s.Of(s.Grow(1), s.Padding(6), s.Background(s.Transparent))
	empty      = s.Of(s.Position(s.Absolute), s.Top(6), s.Left(6), s.Padding(16), s.TextColor(s.Palette.TextMuted))
	footer     = s.Of(s.Direction(s.Horizontal), s.Padding(8, 16), s.Gap(16))
	names      = s.Of(s.Grow(1), s.Gap(1))
	name       = s.SingleLine(true)
	detail     = s.Of(s.FontSize(11), s.SingleLine(true), s.Opacity(0.75))
	rowBox     = s.Of(s.Padding(0), s.Background(s.Transparent))
	banner     = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Padding(8, 16),
		s.Background(s.Palette.Warning.Alpha(0.15)))
	bannerText = s.Of(s.Grow(1), s.FontSize(12))
)

// View makes the panel's content. It runs once, as the panel is made.
func (p *Panel) View() {
	c := ui.Current()
	p.ctx = c
	type key struct {
		query string
		gen   int
	}
	p.results = ui.NewAsync(func() key { return key{p.Query.Get(), p.gen.Get()} },
		func(ctx context.Context, k key) ([]search.Result, error) {
			rs, err := p.deps.Search(ctx, k.query)
			if err != nil && ctx.Err() == nil {
				// The query is the user's: it stays out of the log.
				slog.Warn("search failed", "err", err)
				return nil, nil
			}
			return rs, err
		})
	results := func() []search.Result { return p.results.Get() }
	p.followResults(results)

	vibrant := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent) // the material shows through
		}
		return s.Attr{}
	}))
	// The search field has the keyboard while the panel shows: it sees the
	// keys first (textKey), and the window's shortcuts take them while
	// another element has the focus, as the list after a click.
	ui.Shortcut(0, ui.KeyEscape, p.escape)
	ui.Shortcut(0, ui.KeyDown, func() { p.move(1) })
	ui.Shortcut(0, ui.KeyUp, func() { p.move(-1) })
	ui.Shortcut(0, ui.KeyEnter, p.enter)
	ui.Shortcut(theme.Primary, ui.KeyEnter, func() { p.runAction(actions.Reveal) })
	ui.Shortcut(theme.Primary|ui.Shift, ui.KeyC, func() { p.runAction(actions.CopyPath) })
	ui.Shortcut(theme.Primary, ui.KeyK, p.toggleMenu)
	ui.Shortcut(theme.Primary, ui.KeyComma, p.openSettings)
	ui.Shortcut(theme.Primary, ui.KeyD, func() { p.runAction(actions.Favorite) })

	ui.Column().Style(theme.Fill).Children(func() {
		ui.Row().Style(searchRow).Children(func() {
			ui.Icon(searchIcon).Style(glass)
			// The field takes Enter while it has the keyboard, before the
			// window's shortcut.
			p.input = ui.TextInput(p.Query).Placeholder(locales.PanelPlaceholder).OnSubmit(p.enter).
				OnTextKey(p.textKey).Label(locales.PanelSearchLabel).Style(field)
		})
		ui.Divider()
		ui.Show(func() bool { return p.Banner.Get() != NoBanner }, func() {
			ui.Row().Style(banner).Children(func() {
				ui.Text(func() string {
					if p.Banner.Get() == FoldersHeld {
						return locales.PanelFoldersHeld()
					}
					return locales.PanelNoAccess()
				}).Style(bannerText)
				ui.Button(locales.PanelAllowAccess).OnClick(func() {
					if p.deps.AllowAccess != nil {
						p.deps.AllowAccess()
					}
				})
			})
		})
		ui.Box().Style(resultsBox).Children(func() {
			p.list = ui.List(results, func(r search.Result) string { return r.ID }, p.row).
				Select(p.chosen).RowLabel(RowTitle).
				RowStyle(rowBox).OnActivate(func(search.Result) { p.open() }).
				Label(locales.PanelResultsLabel).Style(list)
			ui.Show(func() bool { return len(results()) == 0 }, func() {
				ui.Text(p.emptyText).Style(empty)
			})
			p.actionsMenu()
		})
		ui.Divider()
		ui.Row().Style(footer).Children(func() {
			ui.Text(func() string { return locales.PanelHintToggle(Keys(p.Hotkey.Get())) }).Style(theme.Hint, s.Grow(1))
			ui.Show(func() bool { return p.Indexing.Get() >= 0 }, func() {
				ui.Text(func() string { return locales.PanelIndexing(p.Indexing.Get()) }).Style(theme.Hint)
			}, func() {
				ui.Text(p.keysHint).Style(theme.Hint)
			})
		})
	})
	p.trashAlert()
}

// textKey takes the keys of the search field that are the panel's: Tab
// for the actions, and the shortcuts with Command (Control elsewhere),
// before the field moves the focus or edits with them.
func (p *Panel) textKey(k ui.TextKey) bool {
	switch {
	case k.Key == ui.KeyTab && k.Mods == 0:
		p.toggleMenu()
	case k.Key == ui.KeyEnter && k.Mods == theme.Primary:
		p.runAction(actions.Reveal)
	case k.Key == ui.KeyC && k.Mods == theme.Primary|ui.Shift:
		p.runAction(actions.CopyPath)
	case k.Key == ui.KeyK && k.Mods == theme.Primary:
		p.toggleMenu()
	case k.Key == ui.KeyComma && k.Mods == theme.Primary:
		p.openSettings()
	case k.Key == ui.KeyD && k.Mods == theme.Primary:
		p.runAction(actions.Favorite)
	case (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && k.Mods == 0:
		by := 1
		if k.Key == ui.KeyUp {
			by = -1
		}
		p.move(by)
	default:
		return false
	}
	return true
}

// followResults chooses the first result as the query changes, and keeps
// the choice while the results of the same query change under it.
func (p *Panel) followResults(results func() []search.Result) {
	lastQuery := ""
	ui.WatchFunc(results, func(rs, _ []search.Result) {
		query := p.Query.Peek()
		keep := query == lastQuery && slices.ContainsFunc(rs, func(r search.Result) bool { return r.ID == p.chosen.Peek() })
		if query != lastQuery {
			p.menuOpen.Set(false) // the actions were the result's before
		}
		lastQuery = query
		switch {
		case keep:
		case len(rs) > 0:
			p.chosen.Set(rs[0].ID)
		default:
			p.chosen.Set("")
		}
	}, slices.Equal)
}

// keysHint says what the keys do, Enter copying a calculation's value.
func (p *Panel) keysHint() string {
	if r, ok := p.chosenResult(); ok && r.Kind == search.KindCalc {
		return locales.PanelHintCopy()
	}
	return locales.PanelHintActions()
}

// emptyText says why there are no results.
func (p *Panel) emptyText() string {
	switch {
	case p.Query.Get() == "":
		return locales.PanelTypeToSearch()
	case p.Loading.Get():
		return locales.PanelFindingApps()
	}
	return locales.PanelNoResults()
}

// row shows a result: its icon, its title, where it is, and its kind.
func (p *Panel) row(r search.Result, lr ui.ListRow) {
	ui.Row().Style(s.Dynamic(func() s.Attr {
		if lr.Selected() {
			return theme.RowChosen
		}
		return theme.Row
	})).Children(func() {
		switch {
		case r.Kind == search.KindWeb:
			ui.Icon(globeIcon).Style(theme.Icon, glyph)
		case r.Kind == search.KindCommand:
			ui.Icon(commandIcon).Style(theme.Icon, glyph)
		case r.Kind == search.KindCalc:
			ui.Icon(calcIcon).Style(theme.Icon, glyph)
		default:
			if bitmap := p.deps.Icon(r); bitmap != nil {
				ui.Image(bitmap).Style(theme.Icon)
			} else {
				ui.Avatar(r.Title, nil).Style(theme.Icon) // its initial
			}
		}
		ui.Column().Style(names).Children(func() {
			ui.Text(func() string { return RowTitle(r) }).Style(name)
			if r.Detail != "" {
				// A long folder keeps its start and its end: "~/Projects/…/src".
				ui.Text(r.Detail).Style(detail).TruncateMiddle()
			}
		})
		if r.Favorite {
			ui.Icon(starIcon).Label(locales.PanelFavorite).Style(theme.Tag)
		}
		ui.Text(KindLabel(r.Kind)).Style(theme.Tag)
	})
}

var starIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M12 3.2l2.7 5.5 6 .9-4.4 4.2 1 6-5.3-2.8-5.3 2.8 1-6-4.4-4.2 6-.9z"/></svg>`))

// RowTitle is what a result's row says first, in the app's language: the
// name of an app, a file or a folder, and what a web search or a command
// does with the query.
func RowTitle(r search.Result) string {
	switch r.Kind {
	case search.KindWeb:
		if r.Query == "" {
			return locales.PanelWebOpen(r.Title)
		}
		return locales.PanelWebSearch(r.Title, r.Query)
	case search.KindCommand:
		if r.Query != "" {
			return locales.PanelCommandRun(r.Title, r.Query)
		}
	}
	return r.Title
}

var (
	globeIcon   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z"/></svg>`))
	calcIcon    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><rect x="5" y="3" width="14" height="18" rx="2.5"/><rect x="8" y="6" width="8" height="3.5" rx="1"/><path d="M8.5 13h.01M12 13h.01M15.5 13h.01M8.5 16.5h.01M12 16.5h.01M15.5 16.5h.01" stroke-width="2.2"/></svg>`))
	commandIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M7 9l3 3-3 3M12 15h5"/></svg>`))
	// glyph draws an icon of the theme's in a result's place of an image,
	// in the row's color, which the chosen row changes, dimmed as the
	// detail is.
	glyph = s.Of(s.Padding(3), s.Opacity(0.75))
)

// KindLabel names a kind of result in the app's language.
func KindLabel(k search.Kind) string {
	switch k {
	case search.KindApp:
		return locales.KindApp()
	case search.KindFolder:
		return locales.KindFolder()
	case search.KindFile:
		return locales.KindFile()
	case search.KindWeb:
		return locales.KindWeb()
	case search.KindCommand:
		return locales.KindCommand()
	case search.KindCalc:
		return locales.KindCalc()
	}
	return ""
}

// Keys writes an accelerator as the platform's menus do: "⌥⇧Space" on a
// Mac, "Alt+Shift+Space" elsewhere.
func Keys(accelerator string) string {
	k, err := ui.ParseKeyShortcut(accelerator)
	if err != nil || k.IsZero() {
		return accelerator
	}
	return k.String()
}

// chosenIndex returns the index of the chosen result, -1 for none.
func (p *Panel) chosenIndex(rs []search.Result) int {
	id := p.chosen.Peek()
	return slices.IndexFunc(rs, func(r search.Result) bool { return r.ID == id })
}

// chosenResult returns the result Enter acts on. In a binding, it follows
// the choice and the results.
func (p *Panel) chosenResult() (search.Result, bool) {
	rs := p.results.Peek()
	id := p.chosen.Get()
	i := slices.IndexFunc(rs, func(r search.Result) bool { return r.ID == id })
	if i < 0 {
		return search.Result{}, false
	}
	return rs[i], true
}

// openSettings opens the settings window.
func (p *Panel) openSettings() {
	if p.deps.OpenSettings != nil {
		p.deps.OpenSettings()
	}
}

// enter runs the chosen action while the actions menu is open, and opens
// the chosen result otherwise.
func (p *Panel) enter() {
	if p.menuOpen.Peek() {
		p.runAction(p.menuChosen.Peek())
		return
	}
	p.open()
}

// move chooses the result by rows from the chosen one, or the action
// while the actions menu is open.
func (p *Panel) move(by int) {
	if p.menuOpen.Peek() {
		p.moveMenu(by)
		return
	}
	rs := p.results.Peek()
	if len(rs) == 0 {
		return
	}
	i := max(0, min(p.chosenIndex(rs)+by, len(rs)-1))
	p.chosen.Set(rs[i].ID)
	p.list.ScrollTo(i, 0)
}

// open runs the chosen result's default action. It hides the panel first,
// which gives the keyboard back to the app the user was in before the
// opened one takes it. A calculation has nothing to open: its value is
// copied.
func (p *Panel) open() {
	rs := p.results.Peek()
	i := p.chosenIndex(rs)
	if i < 0 {
		return
	}
	r := rs[i]
	if r.Kind == search.KindCalc {
		p.runAction(actions.CopyResult)
		return
	}
	p.deps.Hide()
	if err := p.deps.Open(r); err != nil {
		slog.Warn("open failed", "kind", r.Kind, "err", actions.Redact(err, r.Path))
		return
	}
	p.used(r)
}

// used tells the history that the user acted on r.
func (p *Panel) used(r search.Result) {
	if p.deps.Used != nil {
		p.deps.Used(r)
	}
}

// escape closes the actions menu, or empties the query, or hides the
// panel when it is empty.
func (p *Panel) escape() {
	if p.menuOpen.Peek() {
		p.menuOpen.Set(false)
		return
	}
	if p.Query.Peek() != "" {
		p.Query.Set("")
		return
	}
	p.deps.Hide()
}
