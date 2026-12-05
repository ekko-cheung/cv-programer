package desktop

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"github.com/ekko-cheung/cv-programer/internal/cloud"
	"github.com/ekko-cheung/cv-programer/internal/desktop/native"
	"github.com/ekko-cheung/cv-programer/internal/history"
)

var shortcutModifiers = [...]struct {
	name string
	flag gfx.Modifiers
}{
	{"Super", gfx.ModifierMeta}, {"Control", gfx.ModifierControl},
	{"Alt", gfx.ModifierAlt}, {"Shift", gfx.ModifierShift},
}

func parseShortcut(value string) (app.GlobalShortcut, error) {
	var shortcut app.GlobalShortcut
	parts := strings.Split(value, "+")
	if len(parts) < 2 {
		return shortcut, errors.New("include at least one shortcut modifier")
	}
	for _, part := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "super", "meta", "command", "cmd":
			shortcut.Modifiers |= gfx.ModifierMeta
		case "control", "ctrl":
			shortcut.Modifiers |= gfx.ModifierControl
		case "alt", "option":
			shortcut.Modifiers |= gfx.ModifierAlt
		case "shift":
			shortcut.Modifiers |= gfx.ModifierShift
		default:
			return shortcut, fmt.Errorf("unknown shortcut modifier %q", part)
		}
	}
	shortcut.Key = strings.ToUpper(strings.TrimSpace(parts[len(parts)-1]))
	if !supportedKey(shortcut.Key) {
		return shortcut, fmt.Errorf("unsupported shortcut key %q", shortcut.Key)
	}
	return shortcut, nil
}

func supportedKey(key string) bool {
	if len(key) == 1 {
		return key[0] >= 'A' && key[0] <= 'Z' || key[0] >= '0' && key[0] <= '9' ||
			strings.ContainsRune("`-=[];'.,/\\", rune(key[0]))
	}
	switch key {
	case "ENTER", "SPACE", "TAB", "ESCAPE":
		return true
	}
	number, ok := strings.CutPrefix(key, "F")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(number)
	return err == nil && n >= 1 && n <= 24
}

func keyName(event gfx.KeyEvent) string {
	if event.Text != "" {
		return strings.ToUpper(event.Text)
	}
	if event.Key >= gfx.KeyF1 && event.Key <= gfx.KeyF12 {
		return "F" + strconv.Itoa(int(event.Key-gfx.KeyF1)+1)
	}
	switch event.Key {
	case gfx.KeyEnter:
		return "ENTER"
	case gfx.KeyTab:
		return "TAB"
	case gfx.KeySpace:
		return "SPACE"
	case gfx.KeyEscape:
		return "ESCAPE"
	}
	return ""
}

func formatShortcut(modifiers gfx.Modifiers, key string) string {
	var parts []string
	for _, modifier := range shortcutModifiers {
		if modifiers&modifier.flag != 0 {
			parts = append(parts, modifier.name)
		}
	}
	return strings.Join(append(parts, key), "+")
}

func (d *desktop) bindShortcut(shortcut app.GlobalShortcut) (func(), error) {
	pressed := func() {
		d.loop.Post(func() {
			if !d.closing && shortcut == d.shortcut {
				d.togglePanel()
			}
		})
	}
	if len(shortcut.Key) == 1 && strings.ContainsRune("`-=[];'.,/\\", rune(shortcut.Key[0])) {
		return native.RegisterPunctuationShortcut(shortcut, pressed)
	}
	return app.RegisterGlobalShortcut(shortcut, pressed)
}

func (d *desktop) setInitialShortcut() error {
	saved := d.settings.Hotkey
	shortcut, err := parseShortcut(saved)
	if err == nil {
		d.stopShortcut, err = d.bindShortcut(shortcut)
	}
	if err == nil {
		d.shortcut = shortcut
		return nil
	}
	fallback := history.DefaultHotkey()
	shortcut, _ = parseShortcut(fallback)
	stop, fallbackErr := d.bindShortcut(shortcut)
	if fallbackErr != nil {
		return fmt.Errorf("Could not register %s or the default shortcut. Choose a new shortcut in Settings.", saved)
	}
	d.stopShortcut, d.shortcut = stop, shortcut
	d.settings.Hotkey = fallback
	return fmt.Errorf("Could not register %s. This session is using %s.", saved, fallback)
}

func (d *desktop) saveSettings(form *settingsPage, updated history.Settings, secret string, syncAfter bool) {
	if form.saving {
		return
	}
	updated = updated.Sanitized()
	shortcut, err := parseShortcut(updated.Hotkey)
	if err != nil {
		form.fail(err)
		return
	}
	var candidate func()
	if !d.headless && (shortcut != d.shortcut || d.stopShortcut == nil) {
		candidate, err = d.bindShortcut(shortcut)
		if err != nil {
			form.fail(fmt.Errorf("cannot register shortcut: %w", err))
			return
		}
	}
	form.saving = true
	goWork(d, func(context.Context) (struct{}, error) {
		if secret == "" || d.headless {
			return struct{}{}, d.store.SaveSettings(updated)
		}
		previous, err := native.LoadSecret()
		if err != nil && !errors.Is(err, app.ErrSecretNotFound) {
			return struct{}{}, err
		}
		defer clear(previous)
		next := []byte(secret)
		defer clear(next)
		if err := native.SaveSecret(next); err != nil {
			return struct{}{}, err
		}
		if err := d.store.SaveSettings(updated); err != nil {
			return struct{}{}, errors.Join(err, native.SaveSecret(previous))
		}
		return struct{}{}, nil
	}, func(_ struct{}, err error) {
		form.saving = false
		if err != nil {
			if candidate != nil {
				candidate()
			}
			form.fail(err)
			invalidate(d.settingsWake)
			return
		}
		if candidate != nil {
			if d.stopShortcut != nil {
				d.stopShortcut()
			}
			d.stopShortcut = candidate
		}
		d.shortcut, d.shortcutWarning = shortcut, ""
		enableUpdateCheck := d.settings.DisableAutoUpdateCheck && !updated.DisableAutoUpdateCheck
		d.settings = updated
		if enableUpdateCheck {
			d.checkForUpdates(false)
		}
		if secret != "" {
			form.hasSecret = true
		}
		form.reset(updated)
		form.message, form.failed = "Saved.", false
		d.applyFonts()
		d.schedulePoll()
		d.prune()
		if syncAfter {
			d.runSync(true)
		} else {
			d.queueSync()
		}
		invalidate(d.settingsWake)
	})
}

func (d *desktop) schedulePoll() {
	if d.pollTimer != nil {
		d.pollTimer.Stop()
		d.pollTimer = nil
	}
	if !d.settings.Sync.Enabled || d.headless {
		if d.dirtyTimer != nil {
			d.dirtyTimer.Stop()
			d.dirtyTimer = nil
		}
		return
	}
	delay := time.Duration(d.settings.Sync.IntervalSecs) * time.Second
	d.pollTimer = time.AfterFunc(delay, func() { d.loop.Post(func() { d.runSync(false) }) })
}

func (d *desktop) queueSync() {
	if d.closing || !d.settings.Sync.Enabled || d.headless || d.dirtyTimer != nil {
		return
	}
	d.dirtyTimer = time.AfterFunc(10*time.Second, func() {
		d.loop.Post(func() {
			d.dirtyTimer = nil
			d.runSync(false)
		})
	})
}

func (d *desktop) runSync(manual bool) {
	if d.closing || !d.settings.Sync.Enabled {
		return
	}
	if d.syncing {
		d.syncPending = true
		return
	}
	if d.dirtyTimer != nil {
		d.dirtyTimer.Stop()
		d.dirtyTimer = nil
	}
	if d.pollTimer != nil {
		d.pollTimer.Stop()
	}
	if d.headless {
		d.syncStatus = cloud.Status{At: time.Now()}
		invalidate(d.settingsWake)
		return
	}
	d.syncing = true
	settings := d.settings
	invalidate(d.settingsWake)
	goWork(d, func(ctx context.Context) (cloud.Report, error) {
		key, err := native.LoadSecret()
		if err != nil {
			return cloud.Report{}, fmt.Errorf("load S3 key: %w", err)
		}
		defer clear(key)
		runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return cloud.Run(runCtx, d.store, settings, string(key))
	}, func(report cloud.Report, err error) {
		d.syncing = false
		d.syncStatus = cloud.Status{At: time.Now(), Report: report}
		if err != nil {
			d.syncStatus.Error = err.Error()
			if manual && d.form != nil {
				d.form.fail(err)
			}
		} else if report.Downloaded > 0 {
			d.prune()
		}
		d.historyChanged(false)
		d.schedulePoll()
		if d.syncPending {
			d.syncPending = false
			d.queueSync()
		}
		invalidate(d.settingsWake)
	})
}
