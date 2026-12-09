package prefs

import (
	"errors"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/locales"
)

// form is the keyword being added or edited, in signals the dialog's
// fields edit.
type form struct {
	open *ui.Signal[bool]
	// index is the edited keyword's place in the list, -1 for a new one.
	index   int
	keyword *ui.Signal[string]
	name    *ui.Signal[string]
	kind    *ui.Signal[string]
	target  *ui.Signal[string]
	args    *ui.Signal[string] // one a line
	err     *ui.Signal[string]
}

func newForm() *form {
	return &form{
		open: ui.NewSignal(false), index: -1,
		keyword: ui.NewSignal(""), name: ui.NewSignal(""), kind: ui.NewSignal(string(commands.URL)),
		target: ui.NewSignal(""), args: ui.NewSignal(""), err: ui.NewSignal(""),
	}
}

// fill shows c in the form, as the keyword at index i (-1 for a new one).
func (f *form) fill(c commands.Command, i int) {
	f.index = i
	f.keyword.Set(c.Keyword)
	f.name.Set(c.Name)
	if c.Kind == "" {
		c.Kind = commands.URL
	}
	f.kind.Set(string(c.Kind))
	f.target.Set(c.Target)
	f.args.Set(strings.Join(c.Args, "\n"))
	f.err.Set("")
	f.open.Set(true)
}

// command is what the form holds.
func (f *form) command() commands.Command {
	c := commands.Command{
		Keyword: strings.TrimSpace(f.keyword.Peek()),
		Name:    strings.TrimSpace(f.name.Peek()),
		Kind:    commands.Kind(f.kind.Peek()),
		Target:  strings.TrimSpace(f.target.Peek()),
	}
	if c.Kind == commands.Run {
		for line := range strings.SplitSeq(f.args.Peek(), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				c.Args = append(c.Args, line)
			}
		}
	}
	return c
}

// commandError says what is wrong with a command, in the app's language.
func commandError(err error, keyword string) string {
	switch {
	case errors.Is(err, commands.ErrNoKeyword):
		return locales.ErrKeywordEmpty()
	case errors.Is(err, commands.ErrKeywordSpace):
		return locales.ErrKeywordSpace()
	case errors.Is(err, commands.ErrDuplicate):
		return locales.ErrKeywordTaken(keyword)
	case errors.Is(err, commands.ErrNoTarget):
		return locales.ErrTargetEmpty()
	case errors.Is(err, commands.ErrScheme):
		return locales.ErrScheme()
	case errors.Is(err, commands.ErrBadURL):
		return locales.ErrURL(commands.Placeholder)
	case errors.Is(err, commands.ErrRelativePath):
		return locales.ErrPath()
	case errors.Is(err, commands.ErrQueryInProgram):
		return locales.ErrProgramQuery()
	}
	return err.Error()
}

var (
	keywordRow  = s.Of(pathRow, s.Gap(12))
	keywordCell = s.Of(s.Width(64), s.FontWeight(s.Bold), s.SingleLine(true))
	nameCell    = s.Of(s.Width(120), s.SingleLine(true))
	formPanel   = s.Of(s.Width(460), s.Padding(20), s.Gap(10))
	formField   = s.Width(s.Fill)
)

func (p *Prefs) keywordsPage() {
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsKeywords).Style(heading)
		ui.Text(locales.SettingsKeywordsHint).Style(note)
	})
	ui.Column().Style(section).Children(func() {
		ui.For(p.commandRows, func(r commandRow) string { return r.c.Keyword }, func(r commandRow) {
			ui.Row().Style(keywordRow).Children(func() {
				ui.Text(r.c.Keyword).Style(keywordCell)
				ui.Text(r.c.Name).Style(nameCell)
				ui.Text(r.c.Target).Style(pathText).TruncateMiddle()
				ui.Button("✎").Label(func() string { return locales.SettingsEdit(r.c.Keyword) }).
					OnClick(func() { p.form.fill(r.c, r.index) })
				ui.Button("✕").Label(func() string { return locales.SettingsRemove(r.c.Keyword) }).
					OnClick(func() { p.removeCommand(r.index) })
			})
		})
		ui.Row().Style(buttons).Children(func() {
			ui.Button(locales.SettingsAddKeyword).OnClick(func() { p.form.fill(commands.Command{}, -1) })
			ui.Button(locales.SettingsDefaults).OnClick(func() {
				p.update(func(v *settings.Settings) { v.Commands = commands.Defaults() })
			})
		})
	})
	p.keywordForm()
}

// commandRow is a keyword of the list, with its place.
type commandRow struct {
	c     commands.Command
	index int
}

func (p *Prefs) commandRows() []commandRow {
	cmds := p.settings.Get().Commands
	rows := make([]commandRow, len(cmds))
	for i, c := range cmds {
		rows[i] = commandRow{c, i}
	}
	return rows
}

func (p *Prefs) removeCommand(i int) {
	p.update(func(v *settings.Settings) {
		if i >= 0 && i < len(v.Commands) {
			v.Commands = slices.Delete(v.Commands, i, i+1)
		}
		if v.Commands == nil {
			v.Commands = []commands.Command{} // none, not the defaults
		}
	})
}

// keywordForm is the dialog adding or editing a keyword.
func (p *Prefs) keywordForm() {
	f := p.form
	ui.Dialog(f.open, func(panel ui.Element) {
		panel.Style(formPanel)
		ui.Field(locales.SettingsKeywordColumn(), func() {
			ui.TextInput(f.keyword).Label(locales.SettingsKeywordColumn).Style(formField)
		})
		ui.Field(locales.SettingsNameColumn(), func() {
			ui.TextInput(f.name).Label(locales.SettingsNameColumn).Style(formField)
		})
		ui.RadioGroup(func() {
			ui.Radio(f.kind, string(commands.URL), locales.SettingsKindURL())
			ui.Radio(f.kind, string(commands.Open), locales.SettingsKindOpen())
			ui.Radio(f.kind, string(commands.Run), locales.SettingsKindRun())
		}).Label(locales.SettingsKindColumn)
		targetLabel := func() string {
			switch commands.Kind(f.kind.Get()) {
			case commands.Open:
				return locales.SettingsTargetOpen()
			case commands.Run:
				return locales.SettingsTargetRun()
			}
			return locales.SettingsTargetURL(commands.Placeholder)
		}
		ui.Text(targetLabel).Style(note)
		ui.TextInput(f.target).Label(targetLabel).Style(formField)
		ui.Show(func() bool { return f.kind.Get() == string(commands.Run) }, func() {
			ui.Text(func() string { return locales.SettingsArgs(commands.Placeholder) }).Style(note)
			ui.TextArea(f.args).Label(func() string { return locales.SettingsArgs(commands.Placeholder) }).Style(formField, s.Height(72))
		})
		ui.Show(func() bool { return f.err.Get() != "" }, func() {
			ui.Text(f.err.Get).Style(warning)
		})
		ui.Row().Style(buttons, s.Justify(s.End), s.Width(s.Fill)).Children(func() {
			ui.Button(locales.SettingsCancel).OnClick(func() { f.open.Set(false) })
			ui.PrimaryButton(locales.SettingsSave).OnClick(p.saveForm)
		})
	})
}

// saveForm saves the keyword of the form, or says what is wrong with it.
func (p *Prefs) saveForm() {
	f := p.form
	c := f.command()
	cmds := p.deps.Settings.Get().Commands
	next := slices.Clone(cmds)
	if f.index >= 0 && f.index < len(next) {
		next[f.index] = c
	} else {
		next = append(next, c)
	}
	if i, err := commands.CheckAll(next); err != nil {
		if i == f.index || f.index < 0 && i == len(next)-1 || errors.Is(err, commands.ErrDuplicate) {
			f.err.Set(commandError(err, c.Keyword))
			return
		}
		// Another keyword was wrong before: say so, rather than save it.
		f.err.Set(commandError(err, next[i].Keyword))
		return
	}
	p.update(func(v *settings.Settings) { v.Commands = next })
	f.open.Set(false)
}
