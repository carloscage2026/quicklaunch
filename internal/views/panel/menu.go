package panel

import (
	"log/slog"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/locales"
)

var (
	menuPanel = s.Of(s.Position(s.Absolute), s.Top(8), s.Right(12), s.Width(240), s.Padding(4), s.Gap(1),
		s.Radius(10), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.25)}))
	menuRow       = s.Of(s.Padding(6, 10), s.Radius(6), s.Width(s.Fill), s.Hover(s.Background(s.Palette.SurfaceHover)))
	menuRowChosen = s.Of(menuRow, s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
		s.Hover(s.Background(s.Palette.Accent)))
	menuRowDanger = s.TextColor(s.Palette.Danger)
)

// ActionLabel names an action in the app's language, as goos names the
// file manager and the trash. favorite says the result is a favorite
// already, which the Favorite action takes out.
func ActionLabel(id actions.ID, goos string, favorite bool) string {
	switch id {
	case actions.Favorite:
		if favorite {
			return locales.ActionFavoriteRemove()
		}
		return locales.ActionFavoriteAdd()
	case actions.Open:
		return locales.ActionOpen()
	case actions.Reveal:
		return locales.ActionReveal(goos)
	case actions.CopyPath:
		return locales.ActionCopyPath()
	case actions.CopyResult:
		return locales.ActionCopyResult()
	case actions.Terminal:
		return locales.ActionTerminal()
	case actions.Trash:
		return locales.ActionTrash(goos)
	}
	return string(id)
}

// menuActions returns the actions of the chosen result, none without one.
func (p *Panel) menuActions() []actions.ID {
	r, ok := p.chosenResult()
	if !ok {
		return nil
	}
	return actions.For(r, p.deps.GOOS)
}

// actionsMenu shows the actions of the chosen result while the menu is
// open, over the top of the results.
func (p *Panel) actionsMenu() {
	ui.Show(p.menuOpen, func() {
		ui.Column().Style(menuPanel).Role(ui.RoleMenu).Label(locales.PanelActionsLabel).Children(func() {
			ui.For(p.menuActions, func(id actions.ID) actions.ID { return id }, func(id actions.ID) {
				ui.Row().Style(s.Dynamic(func() s.Attr {
					switch {
					case p.menuChosen.Get() == id:
						return menuRowChosen
					case id == actions.Trash:
						return s.Of(menuRow, menuRowDanger)
					}
					return menuRow
				})).Role(ui.RoleMenuItem).Label(func() string { return p.actionLabel(id) }).
					OnClick(func() { p.runAction(id) }).Children(func() {
					ui.Text(func() string { return p.actionLabel(id) }).Style(s.SingleLine(true))
				})
			})
		})
	})
}

// actionLabel names an action of the chosen result.
func (p *Panel) actionLabel(id actions.ID) string {
	r, _ := p.chosenResult()
	return ActionLabel(id, p.deps.GOOS, r.Favorite)
}

// toggleMenu opens the actions menu of the chosen result, or closes it.
func (p *Panel) toggleMenu() {
	if p.menuOpen.Peek() {
		p.menuOpen.Set(false)
		return
	}
	ids := p.menuActions()
	if len(ids) == 0 {
		return
	}
	p.menuChosen.Set(ids[0])
	p.menuOpen.Set(true)
}

// moveMenu chooses the action by rows from the chosen one.
func (p *Panel) moveMenu(by int) {
	ids := p.menuActions()
	if len(ids) == 0 {
		return
	}
	i := slices.Index(ids, p.menuChosen.Peek())
	p.menuChosen.Set(ids[max(0, min(i+by, len(ids)-1))])
}

// runAction runs an action on the chosen result, and closes the menu. A
// shortcut of an action the result does not offer, as Reveal for a web
// search, does nothing.
func (p *Panel) runAction(id actions.ID) {
	p.menuOpen.Set(false)
	r, ok := p.chosenResult()
	if !ok || !slices.Contains(actions.For(r, p.deps.GOOS), id) {
		return
	}
	switch id {
	case actions.Open:
		p.open()
	case actions.CopyPath:
		if r.Path != "" {
			p.copy(id, r, r.Path, locales.ToastCopied)
		}
	case actions.CopyResult:
		p.copy(id, r, r.Title, locales.ToastResultCopied) // a calculation's title is its value
	case actions.Trash:
		p.trashTarget.Set(r)
		p.trashOpen.Set(true) // the alert asks first
	case actions.Favorite:
		p.toggleFavorite(r)
	default:
		// Reveal and Terminal take the user to another app: the panel
		// hides first, giving the keyboard back to the app they were in.
		p.deps.Hide()
		if err := p.deps.Act(id, r); err != nil {
			p.failed(id, r, err)
			return
		}
		p.used(r)
	}
}

// copy puts text, of result r, on the clipboard, and says so with the
// message done. The panel stays, for the user to see it.
func (p *Panel) copy(id actions.ID, r search.Result, text string, done func() string) {
	c := p.ctx
	c.WriteClipboardThen(text, func(err error) {
		if err != nil {
			p.failed(id, r, err)
			return
		}
		c.Toast(done())
		p.used(r)
	})
}

// toggleFavorite keeps r among the favorites, or takes it out, and
// searches again, which shows it so.
func (p *Panel) toggleFavorite(r search.Result) {
	if p.deps.ToggleFavorite == nil {
		return
	}
	if p.deps.ToggleFavorite(r) {
		p.ctx.Toast(locales.ToastFavoriteAdded())
	} else {
		p.ctx.Toast(locales.ToastFavoriteRemoved())
	}
	p.Refresh()
}

// trash moves the result the alert asked about to the trash.
func (p *Panel) trash() {
	r := p.trashTarget.Peek()
	if r.Path == "" {
		return
	}
	if err := p.deps.Act(actions.Trash, r); err != nil {
		p.failed(actions.Trash, r, err)
		return
	}
	p.ctx.Toast(locales.ToastTrashed(p.deps.GOOS))
	if p.deps.Changed != nil {
		p.deps.Changed(r.Path)
	}
}

// failed says that an action failed, in a toast, and logs it without the
// result's path or name.
func (p *Panel) failed(id actions.ID, r search.Result, err error) {
	slog.Warn("action failed", "action", id, "kind", r.Kind, "err", actions.Redact(err, r.Path))
	p.ctx.Toast(locales.ToastActionFailed(actions.Redact(err, r.Path)))
}

// trashAlert asks before moving a result to the trash, and gives the
// keyboard back to the search field as it closes.
func (p *Panel) trashAlert() {
	title := func() string { return locales.TrashConfirmTitle(p.deps.GOOS, p.trashTarget.Get().Title) }
	// The buttons' labels are said as the alert is made: in a Dynamic, a
	// change of language makes the alert anew rather than the whole view.
	ui.Dynamic(func() {
		ui.AlertDialog(p.trashOpen, title, locales.TrashConfirmMessage,
			ui.AlertButton{Label: locales.TrashCancel()},
			ui.AlertButton{Label: locales.ActionTrash(p.deps.GOOS), Destructive: true, OnClick: p.trash})
	})
	ui.Watch(p.trashOpen.Get, func(open, was bool) {
		if was && !open {
			p.input.Focus()
		}
	})
}
