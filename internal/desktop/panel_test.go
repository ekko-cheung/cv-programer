package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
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
	assertOK(t, session.Keys("down"))
	if p.selected != 1 {
		t.Fatalf("arrow key selected row %d", p.selected)
	}
	assertOK(t, session.Type("Second"))
	assertOK(t, session.Settle(50*time.Millisecond, 3*time.Second))
	if len(p.items) != 1 || !strings.HasPrefix(p.items[0].Preview, "Second") {
		t.Fatalf("filtered history: %+v", p.items)
	}
	assertOK(t, session.Keys("tab"))
	if p.category != "text" {
		t.Fatalf("Tab selected category %q", p.category)
	}
	assertOK(t, session.Keys("shift+tab"))
	if p.category != "all" {
		t.Fatalf("Shift+Tab selected category %q", p.category)
	}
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
