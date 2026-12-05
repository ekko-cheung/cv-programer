package desktop

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"

	"github.com/ekko-cheung/cv-programer/internal/desktop/native"
	"github.com/ekko-cheung/cv-programer/internal/history"
)

var errClipboardChanged = errors.New("Clipboard changed before paste. Select the item again.")

type clipboard struct {
	mu   sync.Mutex
	seen uint64
}

func dataDir() (string, error) {
	root, err := native.DataRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, history.AppID), nil
}

func (c *clipboard) prime() {
	c.mu.Lock()
	c.seen = native.ClipboardSequence()
	c.mu.Unlock()
}

func (c *clipboard) readChange() (history.Content, time.Time, history.Source, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sequence := native.ClipboardSequence()
	if sequence == 0 || sequence == c.seen {
		return history.Content{}, time.Time{}, history.Source{}, false
	}
	copiedAt := time.Now()
	source := native.ClipboardSource()
	var content history.Content
	if paths, err := app.ClipboardFiles(); err == nil && len(paths) > 0 {
		content = history.Content{Kind: "file", Text: strings.Join(paths, "\n")}
	} else if text, err := app.ClipboardText(); err == nil && text != "" {
		if len(text) <= 1<<20 && strings.TrimSpace(text) != "" {
			content = history.Content{Kind: "text", Text: text}
		}
	} else if image, err := app.ClipboardImagePNG(); err == nil && len(image) > 0 {
		content = history.Content{Kind: "image", PNG: image}
	}
	if native.ClipboardSequence() != sequence {
		return history.Content{}, time.Time{}, history.Source{}, false
	}
	c.seen = sequence
	return content, copiedAt, source, content.Kind != ""
}

func (c *clipboard) write(content history.Content) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	switch content.Kind {
	case "image":
		err = app.SetClipboardImage(content.PNG)
	case "file":
		err = app.SetClipboardFiles(strings.Split(content.Text, "\n"))
	default:
		err = app.SetClipboardText(content.Text)
	}
	if err != nil {
		return 0, err
	}
	c.seen = native.ClipboardSequence()
	return c.seen, nil
}
