package desktop

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/update"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

const releasesURL = "https://github.com/ekko-cheung/cv-programer/releases"

type updates struct {
	client     *update.Client
	version    string
	message    string
	available  *availableUpdate
	downloaded string
	lastCheck  time.Time
	notified   string
	busy       bool
	installing bool
	failed     bool
}

type availableUpdate struct {
	version string
	asset   update.Asset
}

func newUpdates(version, publicKey string, headless bool) updates {
	state := updates{version: version}
	switch {
	case version == "":
		state.message = "Automatic updates are available in release builds."
	case headless || publicKey == "":
		state.message = "This build has no signed update feed."
	default:
		key, err := update.ParsePublicKey(publicKey)
		if err == nil {
			state.client, err = update.New(update.Config{
				FeedURL:    releasesURL + "/latest/download/latest.json",
				PublicKeys: []ed25519.PublicKey{key}, Current: version,
				App: history.AppID, Channel: "stable", MaxAssetBytes: 256 << 20,
			})
		}
		if err != nil {
			state.message, state.failed = "Invalid update configuration.", true
		}
	}
	return state
}

func (d *desktop) checkForUpdates(manual bool) {
	state := &d.updates
	if d.closing || state.client == nil || state.busy {
		return
	}
	if !manual && (d.settings.DisableAutoUpdateCheck || time.Since(state.lastCheck) < 24*time.Hour) {
		return
	}
	state.lastCheck = time.Now()
	state.busy, state.failed, state.message = true, false, "Checking for updates…"
	invalidate(d.settingsWake)
	goWork(d, func(ctx context.Context) (*availableUpdate, error) {
		pruneUpdateCache(state.version)
		return findUpdate(ctx, state.client, runtime.GOOS, runtime.GOARCH)
	}, func(next *availableUpdate, err error) {
		state.busy = false
		defer invalidate(d.settingsWake)
		if err != nil {
			state.failed, state.message = true, "Update check failed. Try again or view releases."
			log.Printf("Check for updates: %v", err)
			return
		}
		if next == nil || state.available == nil || next.version != state.available.version ||
			next.asset.SHA256 != state.available.asset.SHA256 {
			state.downloaded = ""
		}
		state.available = next
		switch {
		case next == nil:
			state.message = "You're up to date."
		case state.downloaded != "":
			state.message = fmt.Sprintf("Version %s is ready to install.", next.version)
		default:
			state.message = fmt.Sprintf("Version %s is available.", next.version)
		}
		if !manual && next != nil && !d.settings.DisableAutoUpdateCheck && state.notified != next.version {
			state.notified = next.version
			_ = app.SendNotification(app.Notification{
				Title: title, Body: state.message + " Open Settings to update.",
			})
		}
	})
}

func findUpdate(ctx context.Context, client *update.Client, goos, goarch string) (*availableUpdate, error) {
	feed, err := client.Check(ctx)
	if err != nil || feed == nil {
		return nil, err
	}
	asset, err := feed.Asset(goos, goarch)
	if err != nil {
		return nil, err
	}
	return &availableUpdate{version: feed.Latest.Version, asset: asset}, nil
}

func (d *desktop) downloadUpdate() {
	state := &d.updates
	if d.closing || state.busy || state.available == nil {
		return
	}
	next := *state.available
	state.busy, state.failed, state.message = true, false, "Downloading and verifying update…"
	invalidate(d.settingsWake)
	goWork(d, func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
		defer cancel()
		cache, err := updateCache()
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(cache, 0o700); err != nil {
			return "", err
		}
		return state.client.Download(ctx, next.asset, filepath.Join(cache, next.version), nil)
	}, func(path string, err error) {
		state.busy = false
		state.downloaded = path
		if err != nil {
			state.failed, state.message = true, "Download failed. Try again or view releases."
			log.Printf("Download update: %v", err)
		} else {
			state.message = fmt.Sprintf("Version %s is ready to install.", next.version)
		}
		invalidate(d.settingsWake)
	})
}

func (d *desktop) installUpdate(form *settingsPage) {
	state := &d.updates
	if d.closing || state.busy || state.downloaded == "" || state.available == nil ||
		d.form != form || form.dirty() || form.saving || form.removingSecret || form.clearing {
		return
	}
	id := "cv-programer"
	if runtime.GOOS == "darwin" {
		id = history.AppID
	}
	options := update.InstallOptions{
		Artifact: state.downloaded, Asset: state.available.asset,
		Version: state.available.version, App: id,
	}
	state.busy, state.installing, state.failed, state.message = true, true, false, "Preparing to restart…"
	invalidate(d.settingsWake)
	goWork(d, func(ctx context.Context) (struct{}, error) {
		if err := ctx.Err(); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, update.Install(options, func() { d.loop.Post(d.quit) })
	}, func(_ struct{}, err error) {
		if err == nil {
			return
		}
		state.busy, state.installing, state.failed = false, false, true
		state.message = "Installation failed. Try again or view releases."
		if errors.Is(err, update.ErrNotWritable) && runtime.GOOS == "darwin" {
			state.message = "Move CV Programer to a writable Applications folder, then try again."
		}
		if errors.Is(err, update.ErrChecksum) || errors.Is(err, update.ErrSize) || errors.Is(err, os.ErrNotExist) {
			state.downloaded = ""
			state.message = "The downloaded update changed or was removed. Download it again."
		}
		log.Printf("Install update: %v", err)
		invalidate(d.settingsWake)
	})
}

func updateCache() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, history.AppID, "updates"), nil
}

func pruneUpdateCache(current string) {
	base, err := updateCache()
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(base)
	for _, entry := range entries {
		order, err := update.Compare(entry.Name(), current)
		if entry.IsDir() && err == nil && order <= 0 {
			// Windows needs the installer to stay here until the restart.
			_ = os.RemoveAll(filepath.Join(base, entry.Name()))
		}
	}
}

func (p *settingsPage) softwareUpdates(c ui.C) {
	d := p.desktop
	state := &d.updates
	p.section(c, "Software updates", func() {
		if state.version != "" {
			ui.Text(c, "Installed version "+state.version).Muted()
		}
		if state.client != nil {
			p.field(c, "Check automatically", func() {
				auto := !p.form.DisableAutoUpdateCheck
				ui.Switch(c, &auto, "Check automatically").Disabled(p.saving)
				p.form.DisableAutoUpdateCheck = !auto
			})
		}
		if state.message != "" {
			label := ui.Paragraph(c, state.message, 2).Muted()
			if state.failed {
				label.Color(c.Theme().Danger)
			}
		}
		ui.Row(c).FillWidth().Items(ui.Center).Gap(8).Children(func() {
			if ui.Button(c, "Check for updates").Outline().Disabled(state.client == nil || state.busy).Clicked() {
				d.loop.Post(func() { d.checkForUpdates(true) })
			}
			if state.downloaded != "" {
				blocked := p.dirty() || p.saving || p.removingSecret || p.clearing
				if ui.Button(c, "Restart to install").Disabled(state.busy || blocked).Clicked() {
					d.loop.Post(func() { d.installUpdate(p) })
				}
			} else if state.available != nil && ui.Button(c, "Download update").Disabled(state.busy).Clicked() {
				d.loop.Post(d.downloadUpdate)
			}
			if ui.Button(c, "View releases").Outline().Disabled(d.headless).Clicked() {
				d.loop.Post(func() {
					if err := app.OpenURL(releasesURL); err != nil {
						p.fail(err)
						invalidate(d.settingsWake)
					}
				})
			}
		})
		if state.downloaded != "" && p.dirty() {
			ui.Paragraph(c, "Save your settings before restarting.", 2).Muted()
		}
	})
}
