package desktop

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

var categories = []string{"all", "text", "code", "link", "image", "file"}
var categoryLabels = [...]string{"All", "Text", "Code", "Links", "Images", "Files"}
var handled = gfx.EventResult{Handled: true, Repaint: true}

type queryKey struct {
	filter   history.Filter
	revision uint64
}

type displayItem struct {
	history.Item
	summary, metadata string
	thumbnail         *ui.EffectState[gfx.Bitmap, string]
	bitmap            gfx.Bitmap
	loaded            bool
}

type panel struct {
	desktop         *desktop
	query, category string
	revision        uint64
	search          *ui.EffectState[history.Snapshot, queryKey]
	searchID        gfx.ID
	lastFilter      history.Filter
	loading         bool
	pinned, glass   bool

	items         []displayItem
	counts        [6]string
	list          ui.ListState
	selected      int
	initialScroll int
	rowKeys       map[int64]int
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
	p.setCounts(nil)
	return p
}

func (p *panel) reopen(pinned bool) *panel {
	next := newPanel(p.desktop)
	next.pinned = pinned
	next.query, next.category = p.query, p.category
	next.items = slices.Clone(p.items)
	next.lastFilter = p.lastFilter
	next.loading = p.loading
	next.counts, next.selected = p.counts, p.selected
	next.rowKeys, next.nextKey = p.rowKeys, p.nextKey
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
	background := c.Theme().Background
	if p.glass {
		background.Alpha = float32(p.desktop.settings.Appearance.GlassOpacity) / 100
	}
	ui.Column(c).Fill().Background(background).Pad(14).Gap(10).Children(func() {
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			p.searchID = ui.ID(c.Key("search"))
			ui.TextField(c, &p.query, "Search clipboard history", "Search clipboard history…", ui.WithID(p.searchID)).Grow(1).AutoFocus().OnKey(p.key)
			label := "Pin window"
			if p.pinned {
				label = "Unpin window"
			}
			if ui.Button(c.Key("window-pin"), label).Outline().Clicked() {
				p.desktop.pinPanel(p)
			}
		})
		p.categoryBar(c)
		p.load(c)
		p.history(c)
		if p.desktop.status != "" {
			ui.Paragraph(c, p.desktop.status, 2).FillWidth().Muted()
		}
		ui.Row(c).FillWidth().Items(ui.Center).Gap(10).Children(func() {
			ui.Text(c, "↑↓ Select   Enter Paste   Tab Category   Esc Close").FontSize(12).MonoFace(p.desktop.mono).Muted().Grow(1).Ellipsis()
			if ui.Button(c, "Settings").Outline().Clicked() {
				p.desktop.loop.Post(p.desktop.showSettings)
			}
		})
	})
}

func (p *panel) load(c ui.C) {
	filter := history.Filter{Category: p.category, Query: p.query}
	if filter != p.lastFilter {
		p.lastFilter = filter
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
	ui.Row(c).FillWidth().Gap(5).Children(func() {
		for index, category := range categories {
			button := ui.Button(c.Key(category), p.counts[index]).Grow(1)
			if p.category != category {
				button.Outline()
			}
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
	if p.loading && len(p.items) == 0 {
		ui.Column(c).Grow(1).FillWidth().Items(ui.Center).Children(func() {
			ui.Text(c, "Loading history…").Muted()
		})
		return
	}
	if len(p.items) == 0 {
		ui.Column(c).Grow(1).FillWidth().Items(ui.Center).Children(func() {
			label := "Nothing here yet. Copy something to get started."
			if p.query != "" || p.category != "all" {
				label = "No matching clipboard items."
			}
			ui.Text(c, label).Muted()
		})
		return
	}
	if p.initialScroll > 0 {
		p.list.ScrollTo(p.initialScroll, ui.ListStart)
		p.initialScroll = 0
	}
	ui.List(c, &p.list, len(p.items), p.row).Grow(1).FillWidth().Scrollbars()
	if p.list.Changed() {
		p.selected = max(0, p.list.Selected())
	}
	if index, ok := p.list.Submitted(); ok && index >= 0 && index < len(p.items) {
		p.paste(p.items[index].ID)
	}
}

func (p *panel) row(row ui.ListRow) {
	item := &p.items[row.Index]
	c := row.C.KeyInt(row.Key)
	row.Element.Items(ui.Center).PadY(3).Gap(5).Children(func() {
		label := item.summary
		body := ui.Button(c, label).Basis(0).Grow(1).Ghost().Pad(8)
		if row.Index == p.selected {
			body.Background(c.Theme().Accent)
		}
		body.Children(func() {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				ui.Text(c, item.Category).Bold().FontSize(11).Muted()
				if item.thumbnail != nil {
					p.preview(c, item)
				} else {
					text := ui.Paragraph(c, item.Preview, 2).FillWidth()
					if item.Category == "code" {
						text.MonoFace(p.desktop.mono)
					}
				}
				ui.Text(c, item.metadata).FontSize(11).Muted().FillWidth().Ellipsis()
			})
		})
		if body.Clicked() {
			p.selected = row.Index
			p.paste(item.ID)
		}
		if item.Kind != "file" {
			label := "Sync"
			if item.Sync {
				label = "Unsync"
			}
			if ui.Button(c.Key("sync"), label).Ghost().Clicked() {
				p.changeItem(item, "sync")
			}
		}
		label = "Pin"
		if item.Pinned {
			label = "Unpin"
		}
		if ui.Button(c.Key("pin"), label).Ghost().Clicked() {
			p.changeItem(item, "pin")
		}
		if ui.Button(c.Key("delete"), "Delete").Ghost().Clicked() {
			p.changeItem(item, "delete")
		}
	})
}

func (p *panel) preview(c ui.C, item *displayItem) {
	if !item.loaded {
		ui.Effect(c, item.thumbnail, item.Blob)
		if bitmap, err, ready := item.thumbnail.Take(); ready {
			item.loaded = true
			if err == nil {
				item.bitmap = bitmap
			}
		}
	}
	if item.bitmap.Pix != nil {
		ui.Image(c, item.bitmap).Size(float32(item.bitmap.Width), float32(item.bitmap.Height)).Label(item.Preview)
	} else {
		ui.Text(c, item.Preview).Muted()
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
	if event.Release {
		return gfx.EventResult{}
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
		}
		return handled
	}
	if len(p.items) == 0 || p.loading {
		return gfx.EventResult{}
	}
	selected := &p.items[p.selected]
	if event.Key == gfx.KeyEnter && (event.Target.IsZero() || event.Target == p.searchID || p.list.HasFocus()) {
		p.paste(selected.ID)
		return handled
	}
	if event.Modifiers&(gfx.ModifierMeta|gfx.ModifierControl) != 0 {
		switch {
		case strings.EqualFold(event.Text, "p"):
			p.changeItem(selected, "pin")
		case event.Key == gfx.KeyBackspace:
			p.changeItem(selected, "delete")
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
		p.counts[index] = fmt.Sprintf("%s  %d", categoryLabels[index], counts[category])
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
	p.selected = min(p.selected, max(0, len(snapshot.Items)-1))
	p.items = make([]displayItem, 0, len(snapshot.Items))
	for index, item := range snapshot.Items {
		old := previous[item.ID]
		view := displayItem{
			Item: item, summary: strings.Join(strings.Fields(item.Preview), " "),
			metadata: itemMetadata(item),
		}
		if item.Blob != "" {
			if old.Blob == item.Blob {
				view.thumbnail, view.bitmap, view.loaded = old.thumbnail, old.bitmap, old.loaded
			} else {
				view.thumbnail = ui.NewEffectKeyed(loadThumbnail)
			}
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
	p.rowKeys = keys
	p.setCounts(snapshot.Counts)
}

func itemMetadata(item history.Item) string {
	source := item.SourceApp
	if source == "" {
		source = "Unknown source"
	}
	size := "Unknown size"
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
		size = strings.TrimPrefix(item.Preview, "Image ") + " · " + size
	}
	copied := "Unknown copy time"
	if item.CopiedAt > 0 {
		copied = time.UnixMilli(item.CopiedAt).Local().Format("2006-01-02 15:04:05")
	}
	return source + " · " + size + " · " + copied
}

var bitmapID atomic.Uint64

func loadThumbnail(ctx context.Context, path string) (gfx.Bitmap, error) {
	file, err := os.Open(path)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	defer file.Close()
	config, err := png.DecodeConfig(file)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return gfx.Bitmap{}, fmt.Errorf("image dimensions are too large for a preview")
	}
	if _, err := file.Seek(0, 0); err != nil {
		return gfx.Bitmap{}, err
	}
	if err := ctx.Err(); err != nil {
		return gfx.Bitmap{}, err
	}
	img, err := png.Decode(file)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	scale := min(1, 200/float64(config.Width), 80/float64(config.Height))
	width, height := max(1, int(float64(config.Width)*scale)), max(1, int(float64(config.Height)*scale))
	pixels := make([]byte, width*height*4)
	for y := range height {
		for x := range width {
			r, g, b, a := img.At(x*config.Width/width, y*config.Height/height).RGBA()
			i := (y*width + x) * 4
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(b>>8), byte(g>>8), byte(r>>8), byte(a>>8)
		}
	}
	return gfx.Bitmap{Pix: pixels, Width: width, Height: height, Stride: width * 4, ID: bitmapID.Add(1)}, nil
}
