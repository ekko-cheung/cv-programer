package desktop

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/cloud"
	"github.com/ekko-cheung/cv-programer/internal/desktop/native"
	"github.com/ekko-cheung/cv-programer/internal/history"
)

type settingsPage struct {
	desktop                                            *desktop
	form                                               history.Settings
	historySize, maxBlob                               string
	opacity                                            ui.SliderState
	intervals                                          []int
	category                                           [4]bool
	secret                                             string
	hasSecret, checkingSecret, removingSecret          bool
	testing, saving, clearing, recording, confirmClear bool
	message                                            string
	failed                                             bool
}

func newSettingsPage(d *desktop) *settingsPage {
	p := &settingsPage{desktop: d, intervals: []int{60, 300, 900, 3600}}
	p.reset(d.settings)
	return p
}

func (p *settingsPage) reset(settings history.Settings) {
	p.form = settings
	p.historySize = strconv.Itoa(settings.MaxItems)
	p.maxBlob = strconv.Itoa(settings.Sync.MaxBlobMB)
	p.opacity.Value = float32(settings.Appearance.GlassOpacity)
	if !slices.Contains(p.intervals, settings.Sync.IntervalSecs) {
		p.intervals = append(p.intervals, settings.Sync.IntervalSecs)
		slices.Sort(p.intervals)
	}
	for i, name := range history.SyncCategories {
		p.category[i] = slices.Contains(settings.Sync.Categories, name)
	}
	p.secret = ""
}

func (p *settingsPage) view(c ui.C) {
	if p.desktop.updates.installing {
		ui.Column(c).Fill().Pad(20).Gap(12).Children(func() {
			ui.Text(c, "Software updates").FontSize(22).Bold()
			ui.Text(c, p.desktop.updates.message)
		})
		return
	}
	ui.Column(c).Fill().Pad(20).Gap(12).Children(func() {
		ui.Text(c, "Settings").FontSize(22).Bold()
		ui.Scroll(c).Grow(1).FillWidth().Scrollbars().Children(func() {
			ui.Column(c).FillWidth().PadRight(8).Gap(14).Children(func() {
				p.softwareUpdates(c)
				ui.Divider(c)
				p.general(c)
				ui.Divider(c)
				p.appearance(c)
				ui.Divider(c)
				p.storage(c)
				ui.Divider(c)
				p.sync(c)
				ui.Divider(c)
				p.data(c)
			})
		})
		ui.Divider(c)
		ui.Row(c).FillWidth().Items(ui.Center).Gap(10).Children(func() {
			message := p.message
			if message == "" {
				message = p.desktop.shortcutWarning
			}
			if message == "" {
				message = p.desktop.status
			}
			label := ui.Paragraph(c, message, 3).Grow(1).Muted()
			if p.failed {
				label.Color(c.Theme().Danger)
			}
			if ui.Button(c, "Save").Disabled(p.saving || p.checkingSecret || !p.dirty()).Clicked() {
				p.save(false)
			}
		})
	})
	ui.Modal(c, &p.confirmClear, "Clear clipboard history?", ui.ModalSpec{
		Description: "Removes saved items and their cached images on this device.", Width: 450,
	}, nil, func() {
		if ui.Button(c, "Cancel").Outline().Clicked() {
			p.confirmClear = false
		}
		if ui.Button(c, "Keep pinned").Outline().Clicked() {
			p.clear(true)
		}
		if ui.Button(c, "Delete all").Destructive().Clicked() {
			p.clear(false)
		}
	})
}

func (p *settingsPage) general(c ui.C) {
	p.section(c, "General", func() {
		p.field(c, "Open clipboard panel", func() {
			label := p.form.Hotkey
			if p.recording {
				label = "Press shortcut…"
			}
			if ui.Button(c.Key("record"), label).Outline().Disabled(p.saving).Clicked() {
				p.recording = true
				p.message, p.failed = "", false
			}
		})
		p.text(c, "History size", "50–20,000 unpinned items", &p.historySize)
	})
}

func (p *settingsPage) appearance(c ui.C) {
	p.section(c, "Appearance", func() {
		p.text(c, "Interface font", "System font", &p.form.Appearance.FontUI)
		p.text(c, "Code font", "System monospace", &p.form.Appearance.FontMono)
		if runtime.GOOS == "windows" {
			p.field(c, "Glass background", func() {
				ui.Switch(c, &p.form.Appearance.Glass, "Glass background").Disabled(p.saving)
			})
			p.field(c, "Glass opacity", func() {
				ui.Slider(c, &p.opacity).Range(30, 95).Step(5).Width(130).Label("Glass opacity").
					Disabled(!p.form.Appearance.Glass || p.saving)
				ui.Text(c, fmt.Sprintf("%d%%", int(p.opacity.Value))).Width(42).Muted()
			})
		}
	})
}

func (p *settingsPage) storage(c ui.C) {
	p.section(c, "S3 storage", func() {
		p.text(c, "Endpoint", "Leave empty for AWS S3", &p.form.S3.Endpoint)
		p.text(c, "Region", "us-east-1", &p.form.S3.Region)
		p.text(c, "Bucket", "", &p.form.S3.Bucket)
		p.text(c, "Path prefix", "", &p.form.S3.Prefix)
		p.text(c, "Access key ID", "", &p.form.S3.AccessKey)
		p.field(c, "Secret access key", func() {
			placeholder := ""
			if p.hasSecret {
				placeholder = "Saved in system credentials"
			}
			ui.TextField(c.Key("secret"), &p.secret, "Secret access key", placeholder).Secure().Grow(1).Disabled(p.saving)
		})
		p.field(c, "Path-style URLs", func() {
			ui.Switch(c, &p.form.S3.PathStyle, "Path-style URLs").Disabled(p.saving)
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Spacer(c).Grow(1)
			if p.hasSecret && ui.Button(c.Key("remove-secret"), "Remove saved secret").Outline().
				Disabled(p.saving || p.checkingSecret).Clicked() {
				p.removeSecret()
			}
			if ui.Button(c, "Test connection").Outline().Disabled(p.saving || p.testing || p.checkingSecret).Clicked() {
				p.testConnection()
			}
		})
	})
}

func (p *settingsPage) sync(c ui.C) {
	p.section(c, "Sync", func() {
		p.field(c, "Enable sync", func() {
			ui.Switch(c, &p.form.Sync.Enabled, "Enable sync").Disabled(p.saving)
		})
		p.field(c, "Sync automatically", func() {
			for i, category := range history.SyncCategories {
				ui.Checkbox(c.Key(category), &p.category[i], categoryLabels[i+1]).Disabled(p.saving)
			}
		})
		p.field(c, "Check for changes every", func() {
			ui.Select(c, &p.form.Sync.IntervalSecs, p.intervals, intervalLabel).Grow(1).
				Label("Check for changes every").Disabled(p.saving)
		})
		p.text(c, "Maximum image size (MB)", "1–100 MB", &p.maxBlob)
		ui.Row(c).FillWidth().Items(ui.Center).Gap(8).Children(func() {
			ui.Paragraph(c, p.syncDescription(), 3).Muted().Grow(1)
			if ui.Button(c, "Sync now").Outline().Disabled(p.saving || p.desktop.syncing || !p.form.Sync.Enabled).Clicked() {
				if p.dirty() {
					p.save(true)
				} else {
					p.desktop.loop.Post(func() { p.desktop.runSync(true) })
				}
			}
		})
	})
}

func (p *settingsPage) data(c ui.C) {
	p.section(c, "Data", func() {
		p.field(c, "Clear clipboard history", func() {
			if ui.Button(c, "Clear…").Destructive().Disabled(p.clearing).Clicked() {
				p.confirmClear = true
			}
		})
	})
}

func (p *settingsPage) section(c ui.C, title string, children func()) {
	ui.Column(c.Key(title)).FillWidth().Gap(7).Children(func() {
		ui.Text(c, title).FontSize(15).Bold()
		children()
	})
}

func (p *settingsPage) field(c ui.C, label string, control func()) {
	ui.Row(c.Key(label)).FillWidth().Items(ui.Center).Gap(8).Children(func() {
		ui.Text(c, label).Width(158).Ellipsis()
		control()
	})
}

func (p *settingsPage) text(c ui.C, label, placeholder string, value *string) {
	p.field(c, label, func() {
		ui.TextField(c, value, label, placeholder).Grow(1).Disabled(p.saving)
	})
}

func intervalLabel(seconds int) string {
	switch seconds {
	case 60:
		return "1 minute"
	case 3600:
		return "1 hour"
	default:
		if seconds%60 == 0 {
			return fmt.Sprintf("%d minutes", seconds/60)
		}
		return fmt.Sprintf("%d seconds", seconds)
	}
}

func (p *settingsPage) syncDescription() string {
	if p.desktop.syncing {
		return "Syncing…"
	}
	status := p.desktop.syncStatus
	if status.At.IsZero() {
		return "Not synced yet."
	}
	when := status.At.Local().Format("15:04:05")
	if status.Error != "" {
		return fmt.Sprintf("Last sync at %s failed. %s", when, status.Error)
	}
	r := status.Report
	return fmt.Sprintf("Last sync at %s · %d uploaded, %d downloaded, %d deleted, %d skipped", when, r.Uploaded, r.Downloaded, r.Deleted, r.Skipped)
}

func (p *settingsPage) recordKey(event gfx.KeyEvent) gfx.EventResult {
	if !p.recording {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape {
		p.recording = false
		return handled
	}
	key := keyName(event)
	if event.Modifiers == 0 || !supportedKey(key) {
		p.fail(errors.New("Use a modifier and a letter, digit, punctuation, function key, Space, Enter or Tab."))
		return handled
	}
	p.form.Hotkey = formatShortcut(event.Modifiers, key)
	p.recording, p.failed, p.message = false, false, ""
	return handled
}

func (p *settingsPage) dirty() bool {
	saved := p.desktop.settings
	if p.secret != "" || p.form.Hotkey != saved.Hotkey || p.historySize != strconv.Itoa(saved.MaxItems) ||
		p.form.DisableAutoUpdateCheck != saved.DisableAutoUpdateCheck ||
		p.form.S3 != saved.S3 || p.form.Sync.Enabled != saved.Sync.Enabled ||
		p.form.Sync.IntervalSecs != saved.Sync.IntervalSecs || p.maxBlob != strconv.Itoa(saved.Sync.MaxBlobMB) ||
		p.form.Appearance != saved.Appearance || int(p.opacity.Value) != saved.Appearance.GlassOpacity {
		return true
	}
	for i, category := range history.SyncCategories {
		if p.category[i] != slices.Contains(saved.Sync.Categories, category) {
			return true
		}
	}
	return false
}

func (p *settingsPage) save(syncAfter bool) {
	size, e1 := strconv.Atoi(p.historySize)
	limit, e2 := strconv.Atoi(p.maxBlob)
	if e1 != nil || e2 != nil {
		p.fail(errors.New("History size and maximum image size must be whole numbers."))
		return
	}
	value := p.form
	value.MaxItems = size
	value.Sync.MaxBlobMB = limit
	value.Appearance.GlassOpacity = int(p.opacity.Value)
	value.Sync.Categories = nil
	for i, category := range history.SyncCategories {
		if p.category[i] {
			value.Sync.Categories = append(value.Sync.Categories, category)
		}
	}
	secret := p.secret
	p.desktop.loop.Post(func() { p.desktop.saveSettings(p, value, secret, syncAfter) })
}

func (p *settingsPage) fail(err error) {
	p.failed, p.message = true, err.Error()
}

func (p *settingsPage) refreshSecret() {
	if p.desktop.headless {
		return
	}
	p.checkingSecret = true
	goWork(p.desktop, func(context.Context) (bool, error) {
		secret, err := native.LoadSecret()
		defer clear(secret)
		if errors.Is(err, app.ErrSecretNotFound) {
			return false, nil
		}
		return len(secret) != 0, err
	}, func(exists bool, err error) {
		p.checkingSecret, p.hasSecret = false, exists
		if err != nil {
			p.fail(err)
		}
		invalidate(p.desktop.settingsWake)
	})
}

func (p *settingsPage) removeSecret() {
	p.checkingSecret, p.removingSecret = true, true
	p.desktop.loop.Post(func() {
		goWork(p.desktop, func(context.Context) (struct{}, error) {
			if p.desktop.headless {
				return struct{}{}, nil
			}
			return struct{}{}, native.SaveSecret(nil)
		}, func(_ struct{}, err error) {
			p.checkingSecret, p.removingSecret = false, false
			if err != nil {
				p.fail(err)
			} else {
				p.hasSecret, p.failed, p.secret, p.message = false, false, "", "Saved secret removed."
			}
			invalidate(p.desktop.settingsWake)
		})
	})
}

func (p *settingsPage) testConnection() {
	config, secret := p.form.S3, p.secret
	p.testing, p.failed, p.message = true, false, "Testing connection…"
	p.desktop.loop.Post(func() {
		goWork(p.desktop, func(ctx context.Context) (struct{}, error) {
			key := []byte(secret)
			if len(key) == 0 && !p.desktop.headless {
				var err error
				key, err = native.LoadSecret()
				if err != nil {
					return struct{}{}, err
				}
			}
			defer clear(key)
			if p.desktop.headless {
				return struct{}{}, nil
			}
			request, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			return struct{}{}, cloud.Test(request, config, string(key))
		}, func(_ struct{}, err error) {
			p.testing = false
			if err != nil {
				p.fail(err)
			} else {
				p.message = "Connection OK. The bucket is readable and writable."
			}
			invalidate(p.desktop.settingsWake)
		})
	})
}

func (p *settingsPage) clear(keepPinned bool) {
	p.confirmClear, p.clearing = false, true
	p.desktop.loop.Post(func() {
		goWork(p.desktop, func(context.Context) (struct{}, error) {
			return struct{}{}, p.desktop.store.Clear(keepPinned)
		}, func(_ struct{}, err error) {
			p.clearing = false
			if err != nil {
				p.fail(err)
			} else {
				p.failed, p.message = false, "History cleared."
			}
			p.desktop.historyChanged(false)
			invalidate(p.desktop.settingsWake)
		})
	})
}
