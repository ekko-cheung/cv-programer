package desktop

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

func TestPanelSearchAndKeyboardSelection(t *testing.T) {
	store, err := history.Open(t.TempDir())
	assertOK(t, err)
	defer store.Close()
	for index, text := range []string{
		"https://example.com",
		"Second clipboard entry with an intentionally long line that should wrap inside the panel without moving the action buttons out of view.",
		"First clipboard entry",
	} {
		assertOK(t, store.Capture(history.Content{Kind: "text", Text: text}, time.Unix(int64(index+1), 0), "Test Editor"))
	}
	for index := range 8 {
		content := history.Content{Kind: "text", Text: fmt.Sprintf("Older clipboard entry %d", index)}
		assertOK(t, store.Capture(content, time.Unix(-int64(index+1), 0), ""))
	}
	d := &desktop{store: store, settings: history.DefaultSettings()}
	p := newPanel(d)
	page := ui.NewPage(ui.PageConfig{View: p.view})
	config := ui.Configure(page, app.Config{Width: 600, Height: 560, OnKey: p.key, OnShortcut: p.key})
	session, err := headless.Open(config, nil, headless.Options{})
	assertOK(t, err)
	defer session.Close()
	assertOK(t, session.Expect("text", "First clipboard entry", "within", "3000"))
	assertOK(t, session.Expect("layout", "clean"))
	assertOK(t, session.Expect("named"))
	first, last := p.list.Visible()
	if last-first < 6 {
		t.Fatalf("compact list visible range is %d–%d", first, last)
	}
	var firstRow, secondRow gfx.Rect
	for _, hit := range session.Snapshot().Hits {
		if hit.Role != gfx.RoleOption {
			continue
		}
		if strings.HasPrefix(hit.Label, "First clipboard entry") {
			firstRow = hit.Bounds
		} else if strings.HasPrefix(hit.Label, "Second clipboard entry") {
			secondRow = hit.Bounds
		}
	}
	assertOK(t, session.Move(secondRow.X+40, secondRow.Y+secondRow.Height/2))
	var secondDelete gfx.Rect
	for _, hit := range session.Snapshot().Hits {
		if hit.Label == "Delete item" && hit.Bounds.Y >= secondRow.Y && hit.Bounds.Y > firstRow.Y+firstRow.Height {
			secondDelete = hit.Bounds
		}
	}
	if secondDelete.Width == 0 {
		t.Fatal("hovered row did not show its delete action")
	}
	assertOK(t, session.Move(secondDelete.X+5, secondDelete.Y+5))
	visible := false
	for _, hit := range session.Snapshot().Hits {
		visible = visible || hit.Label == "Delete item" && hit.Bounds == secondDelete
	}
	if !visible {
		t.Fatal("moving onto a row action hid it")
	}
	assertOK(t, session.Keys("down"))
	if p.selected != 1 {
		t.Fatalf("arrow key selected row %d", p.selected)
	}
	assertOK(t, session.Keys("right"))
	assertOK(t, session.Expect("text", "Clipboard preview", "within", "3000"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if p.preview.loading || !strings.Contains(p.preview.result.text, "out of view.") {
		t.Fatalf("full preview did not load: %+v", p.preview.result)
	}
	assertOK(t, session.Expect("layout", "clean"))
	assertOK(t, session.Keys("esc"))
	if p.preview.open {
		t.Fatal("Escape did not dismiss preview")
	}
	assertOK(t, session.Keys("ctrl+f"))
	assertOK(t, session.Type("Second"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if len(p.items) != 1 || !strings.HasPrefix(p.items[0].Preview, "Second") {
		t.Fatalf("filtered history: %+v", p.items)
	}
	assertOK(t, session.Expect("layout", "clean"))
	assertOK(t, session.Keys("tab"))
	if p.category != "text" {
		t.Fatalf("Tab selected category %q", p.category)
	}
	assertOK(t, session.Keys("shift+tab"))
	if p.category != "all" {
		t.Fatalf("Shift+Tab selected category %q", p.category)
	}
	assertOK(t, session.ClickLabel("Images  0"))
	assertOK(t, session.Expect("text", "No matching clipboard items", "within", "3000"))
	assertOK(t, session.Expect("layout", "clean"))
	if p.category != "image" {
		t.Fatalf("click selected category %q", p.category)
	}
	assertOK(t, session.ClickLabel("Clear search"))
	if p.query != "" {
		t.Fatalf("clear search left query %q", p.query)
	}
}

func TestPanelMediaPreview(t *testing.T) {
	store, err := history.Open(t.TempDir())
	assertOK(t, err)
	defer store.Close()
	var pngData bytes.Buffer
	assertOK(t, png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 72, 48))))
	now := time.Now()
	assertOK(t, store.Capture(history.Content{Kind: "image", PNG: pngData.Bytes()}, now, ""))
	assertOK(t, store.Capture(history.Content{Kind: "file", Text: "First file\nSecond file"}, now.Add(time.Second), "Files"))
	assertOK(t, store.Capture(history.Content{Kind: "text", Text: "go: downloading example.org/first v1.0.0"}, now.Add(-2*time.Second), "Terminal"))
	assertOK(t, store.Capture(history.Content{Kind: "text", Text: "go: downloading example.org/second v1.0.0"}, now.Add(-time.Second), "Terminal"))
	p := newPanel(&desktop{store: store, settings: history.DefaultSettings()})
	page := ui.NewPage(ui.PageConfig{View: p.view})
	session, err := headless.Open(ui.Configure(page, app.Config{Width: 600, Height: 560, OnKey: p.key, OnShortcut: p.key}), nil, headless.Options{})
	assertOK(t, err)
	defer session.Close()

	assertOK(t, session.Expect("text", "First file", "within", "3000"))
	assertOK(t, session.Keys("f2"))
	assertOK(t, session.Expect("text", "File list preview", "within", "3000"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if p.preview.result.text != "First file\nSecond file" {
		t.Fatalf("file preview = %q", p.preview.result.text)
	}
	assertOK(t, session.Keys("esc"))
	assertOK(t, session.ClickLabel("Images  1"))
	assertOK(t, session.Expect("text", "Image 72×48", "within", "3000"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if p.items[0].bitmap.Width != 36 || p.items[0].bitmap.Height != 24 {
		t.Fatalf("thumbnail = %dx%d", p.items[0].bitmap.Width, p.items[0].bitmap.Height)
	}
	assertOK(t, session.Keys("f2"))
	assertOK(t, session.Expect("text", "Image preview", "within", "3000"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if p.preview.result.bitmap.Width != 72 || p.preview.result.bitmap.Height != 48 {
		t.Fatalf("image preview = %+v", p.preview.result.bitmap)
	}
	assertOK(t, session.Expect("layout", "clean"))
	assertOK(t, session.Keys("esc"))
	assertOK(t, session.ClickLabel("Code  2"))
	assertOK(t, session.Expect("text", "Terminal output · 2 clips", "within", "3000"))
	assertOK(t, session.Keys("f2"))
	assertOK(t, session.Expect("text", "Code preview", "within", "3000"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if !strings.Contains(p.preview.result.text, "example.org/second") {
		t.Fatalf("code preview = %q", p.preview.result.text)
	}
	assertOK(t, session.Expect("layout", "clean"))
}

func assertOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func BenchmarkPanelPaint(b *testing.B) {
	store, err := history.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	for i := range 30 {
		content := history.Content{Kind: "text", Text: fmt.Sprintf("Clipboard entry %d with a short preview", i)}
		if err := store.Capture(content, time.Now(), "Test Editor"); err != nil {
			b.Fatal(err)
		}
	}
	d := &desktop{store: store, settings: history.DefaultSettings()}
	p := newPanel(d)
	config := ui.Configure(ui.NewPage(ui.PageConfig{View: p.view}), app.Config{Width: 600, Height: 560})
	driver, err := app.NewDriver(config, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer driver.Close()
	for deadline := time.Now().Add(3 * time.Second); p.loading; {
		if time.Now().After(deadline) {
			b.Fatal("clipboard snapshot timed out")
		}
		if err := driver.Paint(); err != nil {
			b.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := driver.Paint(); err != nil {
			b.Fatal(err)
		}
	}
}
