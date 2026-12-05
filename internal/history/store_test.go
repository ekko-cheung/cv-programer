package history

import (
	"bytes"
	"database/sql"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "clipboard.db"))
	check(t, err)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE items(id INTEGER PRIMARY KEY, uuid TEXT NOT NULL, kind TEXT NOT NULL,
			category TEXT NOT NULL, preview TEXT NOT NULL, content TEXT NOT NULL, blob TEXT,
			hash TEXT NOT NULL UNIQUE, created INTEGER NOT NULL, pinned INTEGER NOT NULL DEFAULT 0,
			sync INTEGER NOT NULL DEFAULT 0);
		INSERT INTO items VALUES(19,'old-uuid','text','text','Legacy','Legacy',NULL,'old-hash',1234,1,1);
		INSERT INTO items VALUES(20,'old-log','text','text','go: downloading example.org/test v1.0.0','go: downloading example.org/test v1.0.0',NULL,'log-hash',1233,0,0);
		INSERT INTO items VALUES(21,'old-link','text','text','git@github.com:team/repo.git','git@github.com:team/repo.git',NULL,'link-hash',1232,0,0);
		CREATE TABLE kv(key TEXT PRIMARY KEY,value TEXT NOT NULL);
		INSERT INTO kv VALUES('settings','{"max_items":555,"appearance":{"font_ui":"Inter"},"sync":{"enabled":true}}');
		CREATE TABLE pending_deletes(uuid TEXT PRIMARY KEY);
		INSERT INTO pending_deletes VALUES ('old-tombstone');
		CREATE TABLE seen_remote(uuid TEXT PRIMARY KEY,etag TEXT NOT NULL);
		INSERT INTO seen_remote VALUES ('old-uuid','etag');
	`)
	check(t, err)
	store, err := Open(dir)
	check(t, err)
	defer store.Close()
	defer db.Close()

	snapshot, err := store.Snapshot(Filter{})
	check(t, err)
	if len(snapshot.Items) != 3 || snapshot.Items[0].ID != 19 || snapshot.Items[0].CopiedAt != 1234 ||
		!snapshot.Items[0].Pinned || !snapshot.Items[0].Sync ||
		snapshot.Items[1].Category != "code" || snapshot.Items[2].Category != "link" {
		t.Fatalf("history after migration: %+v", snapshot)
	}
	settings, err := store.Settings()
	check(t, err)
	if settings.MaxItems != 555 || settings.Appearance != (Appearance{GlassOpacity: 70, FontUI: "Inter"}) ||
		!settings.Sync.Enabled || settings.Sync.IntervalSecs != 300 {
		t.Fatalf("settings after migration: %+v", settings)
	}
	pending, err := store.PendingDeletes()
	check(t, err)
	seen, err := store.Seen("old-uuid", "etag")
	check(t, err)
	if !seen || len(pending) != 1 || pending[0] != "old-tombstone" {
		t.Fatalf("sync state after migration: seen=%v pending=%v", seen, pending)
	}
}

func TestCaptureSearchPasteAndRecopy(t *testing.T) {
	store := openTestStore(t)
	at := time.UnixMilli(3000)
	entry := Content{Kind: "text", Text: "复制 100% _ \\"}
	source := Source{Name: "Editor", Path: filepath.Join(t.TempDir(), "editor")}
	check(t, store.CaptureFrom(entry, at, source))
	check(t, store.Capture(Content{Kind: "text", Text: "Something else"}, at, "Browser"))
	query := Filter{Category: "text", Query: "% _ \\"}
	data, err := store.Snapshot(query)
	check(t, err)
	if len(data.Items) != 1 || data.Counts["all"] != 2 {
		t.Fatalf("literal filter result: %+v", data)
	}
	item := data.Items[0]
	if item.SourceApp != source.Name || item.SourcePath != source.Path || item.SizeBytes.Int64 != int64(len(entry.Text)) {
		t.Fatalf("metadata: %+v", item)
	}
	check(t, store.Touch(item.ID))
	data, err = store.Snapshot(query)
	check(t, err)
	if data.Items[0].CopiedAt != at.UnixMilli() {
		t.Fatal("pasting changed the original copy time")
	}
	check(t, store.Capture(entry, at.Add(time.Second), "Another editor"))
	data, err = store.Snapshot(query)
	check(t, err)
	if len(data.Items) != 1 || data.Items[0].ID != item.ID ||
		data.Items[0].CopiedAt != 4000 || data.Items[0].SourceApp != "Another editor" || data.Items[0].SourcePath != "" {
		t.Fatalf("recopied entry: %+v", data.Items)
	}
}

func TestSnapshotLongHistoryAndMatchBeyondPreview(t *testing.T) {
	store := openTestStore(t)
	at := time.Now()
	for i := range 355 {
		check(t, store.Capture(Content{Kind: "text", Text: fmt.Sprintf("Clipboard entry %d", i)}, at.Add(time.Duration(i)*time.Second), ""))
	}
	long := strings.Repeat("旧内容 ", 100) + "Needle %_"
	check(t, store.Capture(Content{Kind: "text", Text: long}, at, ""))
	all, err := store.Snapshot(Filter{})
	check(t, err)
	if len(all.Items) != 356 || all.Counts["all"] != 356 {
		t.Fatalf("long history has %d visible records and %d counted", len(all.Items), all.Counts["all"])
	}
	filtered, err := store.Snapshot(Filter{Query: "needle %_"})
	check(t, err)
	if len(filtered.Items) != 1 || !strings.HasPrefix(filtered.Items[0].Preview, "…") ||
		!strings.Contains(filtered.Items[0].Preview, "Needle %_") {
		t.Fatalf("search did not provide the matching excerpt: %+v", filtered.Items)
	}
	content, err := store.Content(filtered.Items[0].ID)
	check(t, err)
	if content.Text != long {
		t.Fatal("search excerpt changed the stored content")
	}
}

func TestImageAndFileMetadata(t *testing.T) {
	store := openTestStore(t)
	var imageData bytes.Buffer
	check(t, png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 13, 7))))
	check(t, store.Capture(Content{Kind: "image", PNG: imageData.Bytes()}, time.Now(), "Preview"))
	check(t, store.Capture(Content{Kind: "file", Text: "/one\n/two"}, time.Now(), "Finder"))

	data, err := store.Snapshot(Filter{Category: "image"})
	check(t, err)
	item := data.Items[0]
	if item.SizeBytes.Int64 != int64(imageData.Len()) || item.Preview != "Image 13×7" {
		t.Fatalf("image metadata: %+v", item)
	}
	content, err := store.Content(item.ID)
	check(t, err)
	if !bytes.Equal(content.PNG, imageData.Bytes()) {
		t.Fatal("image could not be restored")
	}
	check(t, store.SetPinned(item.ID, true))
	check(t, store.Clear(true))
	data, err = store.Snapshot(Filter{})
	check(t, err)
	if len(data.Items) != 1 || data.Items[0].ID != item.ID {
		t.Fatalf("clear did not preserve pinned image: %+v", data)
	}
	check(t, store.Clear(false))
	if _, err := os.Stat(item.Blob); !os.IsNotExist(err) {
		t.Fatalf("clear left image blob: %v", err)
	}
}

func TestUploadSelectionAndDeletion(t *testing.T) {
	store := openTestStore(t)
	for _, entry := range []Content{
		{Kind: "text", Text: "https://example.com/a"},
		{Kind: "text", Text: "A normal note"},
		{Kind: "file", Text: "/one"},
	} {
		check(t, store.Capture(entry, time.Now(), ""))
	}
	data, err := store.Snapshot(Filter{Category: "file"})
	check(t, err)
	if !data.Items[0].FileCount.Valid || data.Items[0].FileCount.Int64 != 1 {
		t.Fatal("file count not present")
	}
	check(t, store.SetSync(data.Items[0].ID, true))
	items, err := store.PendingUploads([]string{"link"})
	check(t, err)
	if len(items) != 1 || items[0].Category != "link" {
		t.Fatalf("unexpected uploads: %+v", items)
	}
	item := items[0]
	finish, err := store.BeginUpload(item)
	check(t, err)
	defer finish()
	check(t, store.Delete(item.ID))
	check(t, store.MarkUploaded(item, 1, "etag"))
	pending, err := store.PendingDeletes()
	check(t, err)
	if len(pending) != 1 || pending[0] != item.UUID {
		t.Fatalf("deleting during an upload lost the tombstone: %v", pending)
	}
	check(t, store.CompleteDelete(item.UUID, "deleted-etag"))
	item.UUID, item.Hash = "incoming", "incoming-hash"
	inserted, err := store.InsertRemote(item, nil)
	check(t, err)
	duplicate, err := store.InsertRemote(item, nil)
	check(t, err)
	deleted, err := store.DeleteRemote(item.UUID)
	check(t, err)
	pending, err = store.PendingDeletes()
	check(t, err)
	if !inserted || duplicate || !deleted || len(pending) != 0 {
		t.Fatalf("remote insert/delete must deduplicate and avoid another tombstone")
	}
}

func TestClassifyText(t *testing.T) {
	for _, example := range []struct{ text, want string }{
		{"https://example.com/a?b=1", "link"},
		{"git@github.com:team/repo.git", "link"},
		{"ssh://git@example.com/team/repo.git", "link"},
		{"go: downloading golang.org/x/sys v1.2.3\ngo: downloading golang.org/x/net v1.2.3", "code"},
		{"$ git status\nOn branch main", "code"},
		{"Email git@example.com for help", "text"},
		{"fn main() {\n    let x = 1;\n    println!(\"{}\", x);\n}", "code"},
		{"const a = (b) => { return b; };", "code"},
		{"Meeting moved to 3pm tomorrow, bring the notes.", "text"},
	} {
		if got := ClassifyText(example.text); got != example.want {
			t.Errorf("classify %q = %s, want %s", example.text, got, example.want)
		}
	}
}
