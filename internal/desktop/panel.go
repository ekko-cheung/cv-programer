package desktop

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

var categories = []string{"all", "text", "code", "link", "image", "file"}
var categoryLabels = [...]string{"All", "Text", "Code", "Links", "Images", "Files"}
var handled = gfx.EventResult{Handled: true, Repaint: true}

var brandMark = gfx.Icon{
	ViewBox: 24, Stroke: 1.9, Cap: gfx.CapRound, Join: gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(10, 8), gfx.CubicTo(5, 4, 1, 11, 5, 15), gfx.QuadTo(7, 18, 10, 16),
		gfx.MoveTo(13, 7), gfx.LineTo(17, 17), gfx.LineTo(21, 7),
	},
}

var clipboardMark = gfx.Icon{
	ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(8, 5), gfx.LineTo(5, 5), gfx.LineTo(5, 21), gfx.LineTo(19, 21),
		gfx.LineTo(19, 5), gfx.LineTo(16, 5),
		gfx.MoveTo(8, 3), gfx.LineTo(16, 3), gfx.LineTo(16, 7), gfx.LineTo(8, 7), gfx.ClosePath(),
		gfx.MoveTo(9, 12), gfx.LineTo(15, 12),
		gfx.MoveTo(9, 16), gfx.LineTo(15, 16),
	},
}

var searchMark = gfx.Icon{
	ViewBox: 24, Stroke: 2, Cap: gfx.CapRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(17, 10), gfx.CubicTo(17, 19.3, 3, 19.3, 3, 10),
		gfx.CubicTo(3, 0.7, 17, 0.7, 17, 10), gfx.ClosePath(),
		gfx.MoveTo(15, 15), gfx.LineTo(21, 21),
	},
}

type queryKey struct {
	filter   history.Filter
	revision uint64
}

type displayItem struct {
	history.Item
	summary, line, size, exactTime string
	section, terminalGroup         string
	terminalContinuation           bool
	metadata                       string
	metadataMinute                 int64
	thumbnail                      *ui.EffectState[gfx.Bitmap, string]
	bitmap                         gfx.Bitmap
	loaded                         bool
}

type panel struct {
	desktop         *desktop
	query, category string
	highlightQuery  string
	revision        uint64
	search          *ui.EffectState[history.Snapshot, queryKey]
	searchID        gfx.ID
	lastFilter      history.Filter
	loading         bool
	pinned, glass   bool
	focusRow        bool
	focusSearch     bool
	preview         panelPreview

	items         []displayItem
	counts        [6]string
	filterLabels  [6]string
	list          ui.ListState
	selected      int
	initialScroll int
	rowKeys       map[int64]int
	sourceIcons   map[string]*sourceIcon
	nextKey       int
}

func newPanel(d *desktop) *panel {
	p := &panel{desktop: d, category: "all", loading: true, rowKeys: make(map[int64]int)}
	p.search = ui.NewEffectKeyed(func(ctx context.Context, key queryKey) (history.Snapshot, error) {
		if err := ctx.Err(); err != nil {
			return history.Snapshot{}, err
		}
		return d.store.Snapshot(key.filter)
	})
	p.list.Key = func(index int) int { return p.rowKeys[p.items[index].ID] }
	p.list.Label = func(index int) string { return p.items[index].summary }
	p.list.NoTypeahead = true
	p.preview.init(d.store)
	p.setCounts(nil)
	return p
}

func (p *panel) reopen(pinned bool) *panel {
	next := newPanel(p.desktop)
	next.pinned = pinned
	next.query, next.category = p.query, p.category
	next.highlightQuery = p.highlightQuery
	next.items = slices.Clone(p.items)
	next.lastFilter = p.lastFilter
	next.loading = p.loading
	next.counts, next.filterLabels, next.selected = p.counts, p.filterLabels, p.selected
	next.rowKeys, next.nextKey = p.rowKeys, p.nextKey
	next.sourceIcons = make(map[string]*sourceIcon, len(p.sourceIcons))
	for path, icon := range p.sourceIcons {
		if icon.loaded {
			next.sourceIcons[path] = icon
		} else {
			next.sourceIcons[path] = &sourceIcon{load: ui.NewEffectKeyed(loadSourceIcon)}
		}
	}
	next.initialScroll, _ = p.list.Visible()
	for i := range next.items {
		item := &next.items[i]
		if item.thumbnail != nil && !item.loaded {
			item.thumbnail = ui.NewEffectKeyed(loadThumbnail)
		}
	}
	return next
}

func (p *panel) view(c ui.C) {
	theme := c.Theme()
	background := theme.CardElevated
	if p.glass {
		background.Alpha = float32(p.desktop.settings.Appearance.GlassOpacity) / 100
	}
	ui.Column(c).Fill().Background(background).Pad(12).Gap(8).Children(func() {
		p.header(c)
		p.categoryBar(c)
		p.load(c)
		p.history(c)
		if p.desktop.status != "" {
			ui.Paragraph(c, p.desktop.status, 2).FillWidth().FontSize(12).
				Pad(8).Radius(theme.Metrics.RadiusControl).Background(theme.Muted).Muted()
		}
		p.footer(c)
	})
	p.preview.view(c, p)
}

func (p *panel) header(c ui.C) {
	theme := c.Theme()
	find := "Ctrl+F"
	if runtime.GOOS == "darwin" {
		find = "⌘F"
	}
	ui.Row(c).FillWidth().Items(ui.Center).Gap(8).Children(func() {
		ui.Row(c).Size(32, 32).Radius(theme.Metrics.RadiusControl).Center().
			Gradient(ui.ToBottomRight, ui.RGB(49, 112, 231), theme.Primary).Children(func() {
			ui.Icon(c, brandMark).Size(20, 20).Color(theme.PrimaryForeground)
		})
		ui.Text(c, "History").FontSize(16).Weight(gfx.WeightSemibold)
		p.searchID = ui.ID(c.Key("search"))
		field := ui.TextField(c, &p.query, "Search clipboard history", "Search as you type  ·  "+find, ui.WithID(p.searchID)).
			Basis(0).Grow(1).Height(34).Radius(theme.Metrics.RadiusControl).Background(theme.Card).
			Icon(searchMark).AutoFocus().OnKey(p.key).
			Focused(ui.Look{}.Border(theme.Ring)).Focus(ui.Look{}.Border(theme.Ring).Ring(0, theme.Ring))
		if p.query != "" && field.Action(clearMark, "Clear search").ActionClicked() {
			p.query = ""
		}
		if p.focusSearch {
			field.RequestFocus()
			p.focusSearch = false
		}
		label := "Keep window on top"
		if p.pinned {
			label = "Turn off always on top"
		}
		button := panelIconButton(c.Key("window-pin"), label, label, windowPinMark, 32)
		if p.pinned {
			button.Background(theme.Primary.WithAlpha(0.14)).Color(theme.Foreground)
		}
		if button.Clicked() {
			p.desktop.pinPanel(p)
		}
	})
}

func (p *panel) footer(c ui.C) {
	theme := c.Theme()
	pin := "Ctrl+P"
	if runtime.GOOS == "darwin" {
		pin = "⌘P"
	}
	ui.Row(c).FillWidth().Items(ui.Center).Gap(8).Children(func() {
		for _, shortcut := range [...]struct{ keys, action string }{
			{"↑ ↓", "Select"}, {"Enter", "Paste"}, {"Tab", "Filter"}, {"→", "Preview"},
			{pin, "Pin"}, {"Del", "Delete"}, {"Esc", "Close"},
		} {
			ui.Row(c).Items(ui.Center).Gap(4).Children(func() {
				ui.Text(c, shortcut.keys).FontSize(11).MonoFace(p.desktop.mono).
					PadX(4).PadY(2).Radius(4).Background(theme.Card).Border(1, theme.Border)
				ui.Text(c, shortcut.action).FontSize(11).Muted()
			})
		}
		ui.Spacer(c).Grow(1)
		if ui.Button(c, "Settings").Ghost().FontSize(12).Clicked() {
			p.desktop.loop.Post(p.desktop.showSettings)
		}
	})
}

func (p *panel) load(c ui.C) {
	filter := history.Filter{Category: p.category, Query: p.query}
	if filter != p.lastFilter {
		p.lastFilter = filter
		p.highlightQuery = strings.Join(strings.Fields(filter.Query), " ")
		p.loading = true
		p.selected = 0
		p.list.ScrollTo(0, ui.ListStart)
	}
	ui.Effect(c, p.search, queryKey{filter: filter, revision: p.revision})
	if snapshot, err, ok := p.search.Take(); ok {
		p.loading = false
		if err != nil {
			p.desktop.status = "Load clipboard history: " + err.Error()
		}
		p.setSnapshot(snapshot)
	}
}

func (p *panel) categoryBar(c ui.C) {
	theme := c.Theme()
	ui.Row(c).FillWidth().Gap(4).Pad(4).Radius(theme.Metrics.RadiusSurface).
		Background(theme.Muted).Children(func() {
		for index, category := range categories {
			button := ui.Button(c.Key(category), p.filterLabels[index]).Basis(0).Grow(1).
				Height(28).PadX(4).Gap(4)
			ink := theme.MutedForeground
			foreground := theme.Foreground
			if p.category == category {
				ink = theme.PrimaryForeground.WithAlpha(0.85)
				foreground = theme.PrimaryForeground
			} else {
				button.Ghost().Hover(ui.Look{}.Background(theme.Card))
			}
			button.Children(func() {
				ui.Text(c, categoryLabels[index]).FontSize(12).Weight(gfx.WeightMedium).Color(foreground)
				ui.Text(c, p.counts[index]).FontSize(10).Color(ink).Ellipsis()
			})
			if button.Clicked() {
				p.changeCategory(index)
			}
		}
	})
}

func (p *panel) changeCategory(index int) {
	p.category = categories[index]
	p.selected = 0
	p.list.ScrollTo(0, ui.ListStart)
}

func (p *panel) history(c ui.C) {
	if len(p.items) == 0 {
		p.emptyHistory(c)
		return
	}
	if p.initialScroll > 0 {
		p.list.ScrollTo(p.initialScroll, ui.ListStart)
		p.initialScroll = 0
	}
	ui.List(c, &p.list, len(p.items), p.row).Grow(1).FillWidth().
		AlwaysScrollbars().ScrollbarSize(10).ScrollbarLabels("Scroll clipboard history", "")
	if p.list.Changed() {
		p.selected = max(0, p.list.Selected())
	}
	if index, ok := p.list.Submitted(); ok && index >= 0 && index < len(p.items) {
		p.paste(p.items[index].ID)
	}
}

func (p *panel) emptyHistory(c ui.C) {
	theme := c.Theme()
	surface := theme.Card
	if p.glass {
		surface = surface.WithAlpha(0.82)
	}
	ui.Column(c).Grow(1).FillWidth().Center().Gap(8).Radius(theme.Metrics.RadiusSurface).
		Background(surface).Border(1, theme.Border).Children(func() {
		if p.loading {
			ui.Spinner(c)
			ui.Text(c, "Loading history…").Muted()
			return
		}
		label, detail, icon := "Nothing here yet", "Copy something to get started.", clipboardMark
		if p.query != "" || p.category != "all" {
			label, detail, icon = "No matching clipboard items", "Try another search or category.", searchMark
		}
		ui.Row(c).Size(44, 44).Radius(22).Background(theme.Primary).Center().Children(func() {
			ui.Icon(c, icon).Size(20, 20).Color(theme.PrimaryForeground)
		})
		ui.Text(c, label).FontSize(16).Weight(gfx.WeightSemibold)
		ui.Text(c, detail).FontSize(13).Muted()
	})
}

func (p *panel) row(row ui.ListRow) {
	item := &p.items[row.Index]
	c := row.C
	theme := c.Theme()
	if p.focusRow && row.Index == p.selected {
		row.Element.RequestFocus()
		p.focusRow = false
	}

	row.Element.PadSides(2, 14, 2, 2).Children(func() {
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			if item.section != "" {
				ui.Text(c, item.section).FontSize(11).Bold().Muted().PadSides(3, 8, 1, 8)
			}
			if item.terminalGroup != "" {
				ui.Text(c, item.terminalGroup).FontSize(10).Muted().PadX(8)
			}

			// Use Viva's hit identities so actions stay available as the pointer
			// moves between the row, its preview and the action buttons.
			scope := ui.ID(c.Part("row-content")).Scope()
			canvas := c.Canvas()
			selected := row.Index == p.selected
			hovered := canvas != nil && (canvas.Hovered() == row.ID ||
				canvas.Tree().Within(canvas.Hovered().Scope(), scope))
			focused := canvas != nil && canvas.Tree().Within(canvas.Focused().Scope(), scope)

			surface, border := theme.Card, theme.Border
			if p.glass {
				surface = surface.WithAlpha(0.82)
			}
			if item.terminalContinuation {
				border = theme.Input
			}
			if selected {
				surface = surface.Mix(theme.Chart[1], 0.14)
				border = theme.Chart[1].WithAlpha(0.86)
			} else if hovered {
				surface = surface.Mix(theme.Muted, 0.85)
			}

			ui.Row(c).FillWidth().Height(50).Items(ui.Center).PadX(6).Gap(2).
				Radius(theme.Metrics.RadiusControl).Background(surface).Border(1, border).Children(func() {
				p.rowBody(c, row.Index, item)
				if selected || hovered || focused {
					p.rowActions(c, item)
				} else {
					if item.Sync || item.Synced {
						ui.Icon(c, cloudMark).Size(14, 14).Color(theme.MutedForeground)
					}
					if item.Pinned {
						ui.Icon(c, pinMark).Size(14, 14).Color(theme.MutedForeground)
					}
				}
			})
		})
	})
}

func (p *panel) rowBody(c ui.C, index int, item *displayItem) {
	theme := c.Theme()
	body := ui.Button(c.Key("paste-item"), item.summary).Basis(0).Grow(1).Height(46).
		Ghost().Pad(0).Gap(8).
		Hover(ui.Look{}.Background(gfx.Color{})).Pressed(ui.Look{}.Background(gfx.Color{}))
	body.Tooltip(item.exactTime).Children(func() {
		p.itemIcon(c, item)
		ui.Column(c).Basis(0).Grow(1).Gap(2).Children(func() {
			line := ui.Text(c, item.line).FontSize(13).FillWidth().Ellipsis().
				Highlight(p.highlightQuery, theme.Selection.WithAlpha(0.85))
			if item.Category == "code" {
				line.MonoFace(p.desktop.mono)
			}
			ui.Row(c).FillWidth().Items(ui.Center).Gap(4).Children(func() {
				if item.SourceApp != "" {
					p.sourceAppIcon(c, item)
				}
				ui.Text(c, item.metadataAt(time.Now())).FontSize(10).Muted().Grow(1).Ellipsis()
			})
		})
	})
	if body.Clicked() {
		p.selected = index
		p.list.Select(index)
		p.paste(item.ID)
	}
}

func (p *panel) itemIcon(c ui.C, item *displayItem) {
	theme := c.Theme()
	ui.Row(c).Size(36, 34).Shrink(0).Center().Radius(4).Background(theme.Muted).Children(func() {
		icon := clipboardMark
		switch item.Category {
		case "code":
			icon = codeMark
		case "link":
			icon = linkMark
		case "image":
			if item.thumbnail != nil && !item.loaded {
				ui.Effect(c, item.thumbnail, item.Blob)
				if bitmap, err, ready := item.thumbnail.Take(); ready {
					item.loaded = true
					if err == nil {
						item.bitmap = bitmap
					}
				}
			}
			if item.bitmap.Pix != nil {
				ui.Image(c, item.bitmap).Size(float32(item.bitmap.Width), float32(item.bitmap.Height)).Radius(4).Label(item.Preview)
				return
			}
			icon = imageMark
		case "file":
			icon = fileMark
		}
		tint := theme.MutedForeground
		if item.terminalContinuation || item.terminalGroup != "" {
			tint = theme.Chart[1]
		}
		ui.Icon(c, icon).Size(17, 17).Color(tint)
	})
}

func (p *panel) rowActions(c ui.C, item *displayItem) {
	theme := c.Theme()
	if panelIconButton(c.Key("preview"), "Preview item", "Open full preview (F2)", previewMark, 28).Clicked() {
		p.preview.show(item)
	}
	if item.Kind != "file" {
		label, hint := "Queue item for sync", "Queue a copy for the S3 bucket configured in Settings"
		if item.Sync {
			label, hint = "Remove manual sync request", "Remove the manual S3 sync request. Automatic category rules still apply."
		}
		if item.Synced {
			hint = "Already synced to your configured S3 bucket"
		}
		button := panelIconButton(c.Key("sync"), label, hint, cloudMark, 28)
		if item.Sync || item.Synced {
			button.Background(theme.Primary.WithAlpha(0.15)).Color(theme.Foreground)
		}
		if button.Clicked() {
			p.changeItem(item, "sync")
		}
	}
	label := "Pin item"
	if item.Pinned {
		label = "Unpin item"
	}
	button := panelIconButton(c.Key("pin"), label, label, pinMark, 28)
	if item.Pinned {
		button.Background(theme.Primary.WithAlpha(0.15)).Color(theme.Foreground)
	}
	if button.Clicked() {
		p.changeItem(item, "pin")
	}
	if panelIconButton(c.Key("delete"), "Delete item", "Permanently delete this clipboard item", deleteMark, 28).
		Hover(ui.Look{}.Background(theme.Danger.WithAlpha(0.14)).Color(theme.Danger)).
		Focus(ui.Look{}.Ring(2, theme.Danger)).Clicked() {
		p.changeItem(item, "delete")
	}
}
func (p *panel) changeItem(item *displayItem, action string) {
	d, id := p.desktop, item.ID
	pinned, synced := item.Pinned, item.Sync
	d.loop.Post(func() {
		goWork(d, func(context.Context) (struct{}, error) {
			switch action {
			case "sync":
				return struct{}{}, d.store.SetSync(id, !synced)
			case "pin":
				return struct{}{}, d.store.SetPinned(id, !pinned)
			default:
				return struct{}{}, d.store.Delete(id)
			}
		}, func(_ struct{}, err error) {
			if err != nil {
				d.report(err.Error())
			}
			d.historyChanged(action != "pin")
		})
	})
}

func (p *panel) paste(id int64) {
	if !p.loading {
		p.desktop.loop.Post(func() { p.desktop.paste(id) })
	}
}

func (p *panel) key(event gfx.KeyEvent) gfx.EventResult {
	if event.Release || p.preview.open {
		return gfx.EventResult{}
	}
	primary := event.Modifiers&(gfx.ModifierMeta|gfx.ModifierControl) != 0
	if primary && strings.EqualFold(event.Text, "f") {
		p.focusSearch = true
		p.focusRow = false
		return handled
	}
	switch event.Key {
	case gfx.KeyEscape:
		p.desktop.loop.Post(p.desktop.closePanel)
		return handled
	case gfx.KeyTab:
		step := 1
		if event.Modifiers&gfx.ModifierShift != 0 {
			step = len(categories) - 1
		}
		for i, category := range categories {
			if category == p.category {
				p.changeCategory((i + step) % len(categories))
				break
			}
		}
		return handled
	case gfx.KeyUp, gfx.KeyDown:
		if len(p.items) != 0 {
			step := 1
			if event.Key == gfx.KeyUp {
				step = -1
			}
			p.selected = max(0, min(p.selected+step, len(p.items)-1))
			p.list.Select(p.selected)
			p.list.ScrollIntoView(p.selected)
			p.focusRow = true
		}
		return handled
	}
	if len(p.items) == 0 || p.loading {
		return gfx.EventResult{}
	}
	selected := &p.items[p.selected]
	inSearch := event.Target == p.searchID
	if !primary && (event.Key == gfx.KeyF2 ||
		(!inSearch && (event.Key == gfx.KeyRight || event.Key == gfx.KeySpace || event.Text == " "))) {
		p.preview.show(selected)
		return handled
	}
	if !inSearch && event.Key == gfx.KeyDelete && event.Modifiers == 0 {
		if !event.Repeat {
			p.changeItem(selected, "delete")
		}
		return handled
	}
	if event.Key == gfx.KeyEnter && (event.Target.IsZero() || event.Target == p.searchID || p.list.HasFocus()) {
		p.paste(selected.ID)
		return handled
	}
	if primary {
		switch {
		case strings.EqualFold(event.Text, "p"):
			p.changeItem(selected, "pin")
		case event.Key == gfx.KeyBackspace && (!inSearch || p.query == ""):
			if !event.Repeat {
				p.changeItem(selected, "delete")
			}
		default:
			index, err := strconv.Atoi(event.Text)
			if err != nil || index < 1 || index > 9 || index > len(p.items) {
				return gfx.EventResult{}
			}
			p.paste(p.items[index-1].ID)
		}
		return handled
	}
	return gfx.EventResult{}
}

func (p *panel) setCounts(counts map[string]int) {
	for index, category := range categories {
		p.counts[index] = strconv.Itoa(counts[category])
		p.filterLabels[index] = categoryLabels[index] + "  " + p.counts[index]
	}
}

func (p *panel) setSnapshot(snapshot history.Snapshot) {
	var selected int64
	if p.selected < len(p.items) {
		selected = p.items[p.selected].ID
	}
	previous := make(map[int64]displayItem, len(p.items))
	for _, item := range p.items {
		previous[item.ID] = item
	}
	keys := make(map[int64]int, len(snapshot.Items))
	icons := make(map[string]*sourceIcon)
	p.selected = min(p.selected, max(0, len(snapshot.Items)-1))
	p.items = make([]displayItem, 0, len(snapshot.Items))
	now := time.Now()
	var lastSection string
	for index, item := range snapshot.Items {
		old := previous[item.ID]
		line := strings.Join(strings.Fields(item.Preview), " ")
		if line == "" {
			line = "Whitespace"
		}
		view := displayItem{
			Item: item, summary: line, line: line, size: itemSize(item),
		}
		if item.CopiedAt > 0 {
			view.exactTime = time.UnixMilli(item.CopiedAt).Local().Format("2006-01-02 15:04:05")
		}
		if section := historySection(item, now); section != lastSection {
			view.section, lastSection = section, section
		}
		if item.Blob != "" {
			if old.Blob == item.Blob {
				view.thumbnail, view.bitmap, view.loaded = old.thumbnail, old.bitmap, old.loaded
			} else {
				view.thumbnail = ui.NewEffectKeyed(loadThumbnail)
			}
		}
		if item.SourcePath != "" && icons[item.SourcePath] == nil {
			icon := p.sourceIcons[item.SourcePath]
			if icon == nil {
				icon = &sourceIcon{load: ui.NewEffectKeyed(loadSourceIcon)}
			}
			icons[item.SourcePath] = icon
		}
		if key, ok := p.rowKeys[item.ID]; ok {
			keys[item.ID] = key
		} else {
			p.nextKey++
			keys[item.ID] = p.nextKey
		}
		if item.ID == selected {
			p.selected = index
		}
		p.items = append(p.items, view)
	}
	if p.lastFilter.Query == "" {
		p.groupTerminalClips()
	}
	p.rowKeys, p.sourceIcons = keys, icons
	if len(p.items) > 0 {
		p.list.Select(p.selected)
	}
	p.setCounts(snapshot.Counts)
}

func historySection(item history.Item, now time.Time) string {
	if item.Pinned {
		return "Pinned"
	}
	day := time.UnixMilli(item.ActivityAt).In(now.Location()).Format(time.DateOnly)
	switch day {
	case now.Format(time.DateOnly):
		return "Today"
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Yesterday"
	default:
		return "Earlier"
	}
}

func (p *panel) groupTerminalClips() {
	for start := 0; start < len(p.items); {
		first := &p.items[start]
		end := start + 1
		if first.Category == "code" && first.SourceApp != "" && history.IsTerminalOutput(first.Preview) {
			for end < len(p.items) {
				next, previous := &p.items[end], &p.items[end-1]
				gap := previous.CopiedAt - next.CopiedAt
				if next.section != "" || next.SourceApp != first.SourceApp || next.Category != "code" ||
					gap < 0 || gap > 5_000 || !history.IsTerminalOutput(next.Preview) {
					break
				}
				next.terminalContinuation = true
				end++
			}
			if end-start > 1 {
				first.terminalGroup = fmt.Sprintf("Terminal output · %d clips", end-start)
			}
		}
		start = end
	}
}

func itemSize(item history.Item) string {
	var size string
	if item.FileCount.Valid {
		size = fmt.Sprintf("%d files", item.FileCount.Int64)
		if item.FileCount.Int64 == 1 {
			size = "1 file"
		}
	} else if item.SizeBytes.Valid {
		switch n := item.SizeBytes.Int64; {
		case n < 1024:
			size = fmt.Sprintf("%d B", n)
		case n < 1024*1024:
			size = fmt.Sprintf("%.1f KB", float64(n)/1024)
		default:
			size = fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
		}
	}
	if item.Kind == "image" {
		dimensions := strings.TrimPrefix(item.Preview, "Image ")
		if dimensions != item.Preview && size != "" {
			return dimensions + " · " + size
		}
	}
	return size
}

func (item *displayItem) metadataAt(now time.Time) string {
	minute := now.Unix() / 60
	if item.metadataMinute != minute {
		parts := []string{item.SourceApp, item.size}
		if item.CopiedAt > 0 {
			parts = append(parts, relativeCopyTime(now.Sub(time.UnixMilli(item.CopiedAt))))
		}
		item.metadata = strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " · ")
		item.metadataMinute = minute
	}
	return item.metadata
}

func relativeCopyTime(age time.Duration) string {
	if age < time.Minute {
		return "Just now"
	}
	unit, interval := "minute", time.Minute
	switch {
	case age >= 365*24*time.Hour:
		unit, interval = "year", 365*24*time.Hour
	case age >= 30*24*time.Hour:
		unit, interval = "month", 30*24*time.Hour
	case age >= 24*time.Hour:
		unit, interval = "day", 24*time.Hour
	case age >= time.Hour:
		unit, interval = "hour", time.Hour
	}
	count := age / interval
	if count != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", count, unit)
}
