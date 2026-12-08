// Package icons draws the icons of results and keeps them: an app's or a
// folder's by its path, a file's by its extension, as the file manager
// shows them.
package icons

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

// Cache draws icons the first time a row shows them, a few milliseconds
// each, and keeps them, nil where there is none. Its methods run on the
// main thread.
type Cache struct {
	shell system.Shell
	// size is the icon's side in DIPs, and scale the largest scale factor
	// of the displays, so the icon is sharp on any of them.
	size  int
	scale func() float64
	// byPath holds apps' and folders' icons, byExt files', by their
	// extension in lower case ("" for none).
	byPath map[string]*ui.Bitmap
	byExt  map[string]*ui.Bitmap
}

// New returns an empty cache drawing icons of size DIPs, at the scale that
// scale returns.
func New(shell system.Shell, size int, scale func() float64) *Cache {
	return &Cache{shell: shell, size: size, scale: scale, byPath: map[string]*ui.Bitmap{}, byExt: map[string]*ui.Bitmap{}}
}

// For returns a result's icon, nil where it has none.
func (c *Cache) For(r search.Result) *ui.Bitmap {
	px := int(float64(c.size)*max(1, c.scale()) + 0.5)
	switch r.Kind {
	case search.KindApp, search.KindFolder:
		if r.Path == "" {
			return nil
		}
		if b, ok := c.byPath[r.Path]; ok {
			return b
		}
		b := decode(c.shell.FileIcon(r.Path, px))
		c.byPath[r.Path] = b
		return b
	case search.KindFile:
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(r.Path), "."))
		if b, ok := c.byExt[ext]; ok {
			return b
		}
		var b *ui.Bitmap
		if ext != "" {
			b = decode(c.shell.TypeIcon(ext, px))
		} else {
			b = decode(c.shell.FileIcon(r.Path, px))
		}
		c.byExt[ext] = b
		return b
	}
	return nil
}

// Forget drops the icon of path, as when the app there was updated.
func (c *Cache) Forget(path string) { delete(c.byPath, path) }

func decode(png []byte, err error) *ui.Bitmap {
	if err != nil {
		return nil
	}
	b, err := ui.DecodeBitmap(png)
	if err != nil {
		return nil
	}
	return b
}
