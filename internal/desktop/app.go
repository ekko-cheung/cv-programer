package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/singleinstance"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/cloud"
	"github.com/ekko-cheung/cv-programer/internal/desktop/native"
	"github.com/ekko-cheung/cv-programer/internal/history"
)

const title = "CV Programer"

type desktop struct {
	loop    *app.Application
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup

	store     *history.Store
	settings  history.Settings
	clipboard clipboard
	headless  bool
	launch    chan struct{}

	icon                                app.WindowIcon
	tray                                app.StatusIcon
	keeper, panelWindow, settingsWindow *app.Window
	panel                               *panel
	form                                *settingsPage
	panelGeneration                     uint64
	panelWake, settingsWake             *app.Invalidator
	target                              native.Target
	pastePending                        bool
	status                              string

	shortcut                app.GlobalShortcut
	stopShortcut, stopWatch func()
	shortcutWarning         string
	closing                 bool
	mono                    gfx.MonoFace

	pollTimer, dirtyTimer *time.Timer
	syncing, syncPending  bool
	syncStatus            cloud.Status
	updates               updates
}

func Run(iconPNG, trayPNG []byte, headless bool, version, updatePublicKey string) error {
	ctx, cancel := context.WithCancel(context.Background())
	d := &desktop{ctx: ctx, cancel: cancel, headless: headless}
	d.updates = newUpdates(version, updatePublicKey, headless)
	defer cancel()

	var dir string
	if headless {
		var err error
		dir, err = os.MkdirTemp("", "cv-programer-headless-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
	} else {
		d.launch = make(chan struct{}, 1)
		instance, primary, err := singleinstance.SingleInstance(history.AppID, os.Args[1:], func([]string) {
			signal(d.launch)
		})
		if err != nil {
			return fmt.Errorf("start single instance: %w", err)
		}
		if !primary {
			return nil
		}
		defer instance.Close()
		dir, err = dataDir()
		if err != nil {
			return err
		}
	}

	store, err := history.Open(dir)
	if err != nil {
		return fmt.Errorf("open clipboard history: %w", err)
	}
	d.store = store
	defer func() {
		cancel()
		d.workers.Wait()
		store.Close()
	}()
	if d.settings, err = store.Settings(); err != nil {
		return err
	}
	if d.icon, err = windowIcon(iconPNG); err != nil {
		return err
	}
	d.tray = d.icon.StatusIcon(32)
	if runtime.GOOS == "darwin" {
		icon, err := windowIcon(trayPNG)
		if err != nil {
			return err
		}
		d.tray = app.StatusIcon{Size: icon.Size, RGBA: icon.RGBA, Template: true}
	}
	return app.RunApplication(d.start)
}

func (d *desktop) start(loop *app.Application) error {
	d.loop = loop
	if !d.headless {
		native.Setup()
	}
	d.applyFonts()
	loop.OnQuitRequest(func(func()) { d.quit() })
	loop.OnReopen(d.showPanel)
	if d.headless {
		return d.openPanel(false, nil)
	}

	// Viva keeps its event loop alive while any window exists. A notification
	// window can be hidden immediately without taking keyboard focus.
	keeper, err := loop.OpenWindow(app.Config{
		Title: title, Width: 1, Height: 1, Icon: d.icon,
		WindowMode: app.WindowNotification, Transparent: true,
	}, new(gfx.Canvas))
	if err != nil {
		return err
	}
	d.keeper = keeper
	keeper.Hide()
	status := app.StatusItemConfig{
		Tooltip: title,
		Icon:    d.tray,
		Menu:    d.statusMenu,
		OnClick: func(click app.StatusClick) {
			if !click.PanelDismissed {
				d.togglePanel()
			}
		},
	}
	if runtime.GOOS == "darwin" {
		status.OnClick = nil
	}
	if _, err := loop.AddStatusItem(status); err != nil {
		return err
	}
	d.workers.Go(func() {
		for {
			select {
			case <-d.ctx.Done():
				return
			case <-d.launch:
				loop.Post(d.showPanel)
			}
		}
	})

	if err := d.startClipboard(); err != nil {
		d.report("Clipboard monitoring: " + err.Error())
	}
	if err := d.setInitialShortcut(); err != nil {
		d.shortcutWarning = err.Error()
	}
	d.schedulePoll()
	d.checkForUpdates(false)
	return nil
}

func (d *desktop) statusMenu() []app.MenuItem {
	menu := []app.MenuItem{
		{ID: "show", Title: "Show Clipboard", OnSelect: d.showPanel},
		{ID: "settings", Title: "Settings…", OnSelect: d.showSettings},
	}
	if d.updates.available != nil {
		menu = append(menu, app.MenuItem{ID: "update", Title: "Update available…", OnSelect: d.showSettings})
	}
	menu = append(menu, app.MenuItem{ID: "quit", Title: "Quit", OnSelect: d.quit})
	if d.status != "" {
		menu = append([]app.MenuItem{{ID: "status", Title: d.status, Disabled: true}}, menu...)
	}
	return menu
}

func (d *desktop) quit() {
	if d.closing {
		return
	}
	d.closing = true
	d.cancel()
	if d.stopShortcut != nil {
		d.stopShortcut()
	}
	if d.stopWatch != nil {
		d.stopWatch()
	}
	if d.pollTimer != nil {
		d.pollTimer.Stop()
	}
	if d.dirtyTimer != nil {
		d.dirtyTimer.Stop()
	}
	d.loop.Quit()
}

func (d *desktop) startClipboard() error {
	d.clipboard.prime()
	changes := make(chan struct{}, 1)
	stop, err := native.WatchClipboard(d.ctx.Done(), func() { signal(changes) })
	if err != nil {
		return err
	}
	d.stopWatch = stop
	d.workers.Go(func() {
		for {
			select {
			case <-d.ctx.Done():
				return
			case <-changes:
				content, at, source, changed := d.clipboard.readChange()
				if !changed {
					continue
				}
				err := d.store.CaptureFrom(content, at, source)
				d.loop.Post(func() {
					if d.closing {
						return
					}
					if err != nil {
						d.report("Capture clipboard: " + err.Error())
						return
					}
					d.historyChanged(true)
					d.prune()
				})
			}
		}
	})
	return nil
}

func signal(events chan<- struct{}) {
	select {
	case events <- struct{}{}:
	default:
	}
}

func goWork[T any](d *desktop, run func(context.Context) (T, error), done func(T, error)) {
	d.workers.Go(func() {
		result, err := run(d.ctx)
		if d.ctx.Err() != nil {
			return
		}
		d.loop.Post(func() {
			if !d.closing {
				done(result, err)
			}
		})
	})
}

func (d *desktop) report(message string) {
	d.status = message
	log.Print(message)
	invalidate(d.panelWake)
	invalidate(d.settingsWake)
}

func invalidate(wake *app.Invalidator) {
	if wake != nil {
		wake.Invalidate()
	}
}

func (d *desktop) historyChanged(sync bool) {
	if d.panel != nil {
		d.panel.revision++
		invalidate(d.panelWake)
	}
	if sync {
		d.queueSync()
	}
}

func (d *desktop) prune() {
	keep := d.settings.MaxItems
	goWork(d, func(context.Context) (struct{}, error) {
		return struct{}{}, d.store.Prune(keep)
	}, func(_ struct{}, err error) {
		if err != nil {
			d.report("Prune history: " + err.Error())
		}
		d.historyChanged(false)
	})
}

func (d *desktop) showPanel() {
	if d.closing {
		return
	}
	d.checkForUpdates(false)
	if d.panelWindow != nil && !d.panelWindow.Closed() {
		d.panelWindow.Show()
		return
	}
	if !d.headless {
		d.target = native.ForegroundTarget()
	}
	if err := d.openPanel(false, nil); err != nil {
		d.report("Open clipboard: " + err.Error())
	}
}

func (d *desktop) togglePanel() {
	if d.panelWindow != nil && !d.panelWindow.Closed() {
		d.closePanel()
		return
	}
	d.showPanel()
}

func (d *desktop) closePanel() {
	if d.panelWindow != nil {
		d.panelWindow.Close()
		d.panelWindow = nil
		d.panel = nil
	}
}

func (d *desktop) openPanel(pinned bool, state *panel) error {
	old := d.panelWindow
	if state == nil {
		state = newPanel(d)
	}
	mode := app.WindowPanel
	var origin *gfx.Point
	if old != nil {
		if frame, ok := old.Frame(); ok && pinned {
			origin = &gfx.Point{X: frame.X, Y: frame.Y}
		}
	}
	if pinned {
		mode = app.WindowFrameless
	}
	generation := d.panelGeneration + 1
	wake := new(app.Invalidator)
	config := app.Config{
		Title: "Clipboard", Class: history.AppID, Icon: d.icon, Width: 600, Height: 560,
		MinWidth: 600, MinHeight: 560, Origin: origin, WindowMode: mode,
		Invalidator: wake,
		OnKey:       state.key, OnShortcut: state.key,
		OnClosed: func() {
			if generation == d.panelGeneration {
				d.panelWindow, d.panel = nil, nil
			}
		},
	}
	page := ui.PageConfig{View: state.view, Root: "clipboard", FollowSystemTheme: true, EllipsisTooltips: true}
	if runtime.GOOS == "windows" && d.settings.Appearance.Glass && !d.headless {
		config.WindowBackdrop = func() app.BackdropStyle {
			return app.BackdropStyle{Kind: app.BackdropAcrylic, Dark: app.SystemAppearance() == app.AppearanceDark}
		}
		config.OnBackdropChange = func(active bool) { state.glass = active }
		page.Background = new(gfx.Color)
	}
	window, err := ui.OpenWindow(d.loop, config, page)
	if err != nil {
		return err
	}
	d.panelGeneration = generation
	d.panelWindow, d.panel = window, state
	d.panelWake = wake
	state.pinned = pinned
	if pinned && !d.headless {
		if err := window.SetAlwaysOnTop(true); err != nil {
			d.report(err.Error())
		}
	}
	if old != nil {
		old.Close()
	}
	d.panelWake.Invalidate()
	return nil
}

func (d *desktop) pinPanel(state *panel) {
	d.loop.Post(func() {
		if d.panel != state {
			return
		}
		pinned := !state.pinned
		replacement := state.reopen(pinned)
		if err := d.openPanel(pinned, replacement); err != nil {
			d.report(err.Error())
		}
	})
}

func (d *desktop) showSettings() {
	d.checkForUpdates(false)
	if d.settingsWindow != nil && !d.settingsWindow.Closed() {
		d.closePanel()
		d.settingsWindow.Show()
		return
	}
	form := newSettingsPage(d)
	wake := new(app.Invalidator)
	window, err := ui.OpenWindow(d.loop, app.Config{
		Title: "Settings", Class: history.AppID, Icon: d.icon, Width: 600, Height: 700,
		MinWidth: 520, MinHeight: 480, Invalidator: wake,
		OnKey: form.recordKey, OnShortcut: form.recordKey,
		CaptureMenuKeys: func() bool { return form.recording },
		OnCloseRequest: func(allow func()) {
			if !form.saving && !form.removingSecret && !d.updates.installing {
				allow()
			}
		},
		OnClosed: func() { d.settingsWindow, d.form = nil, nil },
	}, ui.PageConfig{View: form.view, Root: "settings", FollowSystemTheme: true, EllipsisTooltips: true})
	if err != nil {
		d.report("Open settings: " + err.Error())
		return
	}
	d.settingsWindow, d.form = window, form
	d.settingsWake = wake
	d.closePanel()
	form.refreshSecret()
}

func (d *desktop) paste(id int64) {
	if d.closing || d.pastePending || d.panel == nil {
		return
	}
	d.status = ""
	d.pastePending = true
	target, generation := d.target, d.panelGeneration
	goWork(d, func(context.Context) (history.Content, error) { return d.store.Content(id) },
		func(content history.Content, err error) {
			defer func() { d.pastePending = false }()
			if generation != d.panelGeneration || d.panel == nil {
				return
			}
			if err != nil {
				d.report("Read clipboard item: " + err.Error())
				return
			}
			sequence, err := d.clipboard.write(content)
			if err != nil {
				d.report("Copy clipboard item: " + err.Error())
				return
			}
			d.closePanel()
			goWork(d, func(context.Context) (struct{}, error) { return struct{}{}, d.store.Touch(id) },
				func(_ struct{}, err error) {
					if err != nil {
						d.report(err.Error())
					}
					d.historyChanged(false)
				})
			if d.headless {
				return
			}
			d.loop.Post(func() { d.pasteInto(target, sequence) })
		})
}

func (d *desktop) pasteInto(target native.Target, sequence uint64) {
	if d.closing || !native.ActivateTarget(target) {
		if !d.closing {
			d.pasteFeedback(native.ErrPasteTarget)
		}
		return
	}
	time.AfterFunc(150*time.Millisecond, func() {
		d.loop.Post(func() {
			if d.closing || d.panel != nil {
				return
			}
			if native.ClipboardSequence() != sequence {
				d.pasteFeedback(errClipboardChanged)
				return
			}
			if err := native.SendPaste(target); err != nil {
				d.pasteFeedback(err)
			}
		})
	})
}

func (d *desktop) pasteFeedback(err error) {
	d.report(err.Error())
	_ = app.SendNotification(app.Notification{Title: title, Body: err.Error()})
}

func (d *desktop) applyFonts() {
	appearance := d.settings.Appearance
	if appearance.FontUI == "" {
		app.SetInterfaceFontFamily("")
	} else {
		app.SetInterfaceFontFamily(firstFont(appearance.FontUI, app.FontFamilies()))
	}
	d.mono = gfx.MonoSystem
	if appearance.FontMono != "" {
		if name := firstFont(appearance.FontMono, app.MonospaceFamilies()); name != "" {
			d.mono = gfx.MonoFamily(name)
		}
	}
}

func firstFont(list string, names []string) string {
	for option := range strings.SplitSeq(list, ",") {
		option = strings.Trim(strings.TrimSpace(option), "\"'")
		if index := slices.IndexFunc(names, func(name string) bool { return strings.EqualFold(name, option) }); index >= 0 {
			return names[index]
		}
	}
	return ""
}

func windowIcon(data []byte) (app.WindowIcon, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return app.WindowIcon{}, err
	}
	bounds := src.Bounds()
	if bounds.Dx() != bounds.Dy() {
		return app.WindowIcon{}, errors.New("application icon must be square")
	}
	rgba := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)
	return app.WindowIcon{Size: bounds.Dx(), RGBA: rgba.Pix}, nil
}
