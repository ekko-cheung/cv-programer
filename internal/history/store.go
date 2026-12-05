package history

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

var errNoRows = sql.ErrNoRows

type Store struct {
	db      *sql.DB
	blobs   string
	files   sync.Mutex
	uploads map[int64]string
}

type Item struct {
	ID                            int64
	Kind, Category, Preview, Blob string
	CopiedAt, ActivityAt          int64
	SourceApp, SourcePath         string
	SizeBytes, FileCount          sql.NullInt64
	Pinned, Sync, Synced          bool
}

type Content struct {
	Kind, Text string
	PNG        []byte
}

type Source struct {
	Name, Path string
}

type Upload struct {
	ID        int64  `json:"-"`
	UUID      string `json:"uuid"`
	Deleted   bool   `json:"deleted"`
	Kind      string `json:"kind"`
	Category  string `json:"category"`
	Content   string `json:"content"`
	Hash      string `json:"hash"`
	Created   int64  `json:"created"`
	SourceApp string `json:"source_app,omitempty"`
}

type Filter struct {
	Category, Query string
}

type Snapshot struct {
	Items  []Item
	Counts map[string]int
}

func Open(dir string) (*Store, error) {
	blobs := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobs, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "clipboard.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, blobs: blobs}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
		PRAGMA busy_timeout=5000;
		PRAGMA journal_mode=WAL;
		PRAGMA synchronous=NORMAL;
		PRAGMA cache_size=-512;
	`)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
		CREATE TABLE IF NOT EXISTS items(
			id INTEGER PRIMARY KEY, uuid TEXT NOT NULL, kind TEXT NOT NULL,
			category TEXT NOT NULL, preview TEXT NOT NULL, content TEXT NOT NULL,
			blob TEXT, hash TEXT NOT NULL UNIQUE, created INTEGER NOT NULL,
			pinned INTEGER NOT NULL DEFAULT 0, sync INTEGER NOT NULL DEFAULT 0,
			synced INTEGER NOT NULL DEFAULT 0, source_app TEXT, copied_at INTEGER, source_path TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_items_created ON items(created DESC);
		CREATE TABLE IF NOT EXISTS kv(key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS pending_deletes(uuid TEXT PRIMARY KEY);
		CREATE TABLE IF NOT EXISTS seen_remote(uuid TEXT PRIMARY KEY, etag TEXT NOT NULL);
	`)
	if err != nil {
		return err
	}
	for _, column := range []struct{ name, add string }{
		{"synced", "ALTER TABLE items ADD COLUMN synced INTEGER NOT NULL DEFAULT 0"},
		{"source_app", "ALTER TABLE items ADD COLUMN source_app TEXT"},
		{"copied_at", "ALTER TABLE items ADD COLUMN copied_at INTEGER; UPDATE items SET copied_at=created"},
		{"source_path", "ALTER TABLE items ADD COLUMN source_path TEXT"},
	} {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('items') WHERE name=?)", column.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(column.add); err != nil {
				return err
			}
		}
	}
	if err := migrateTextCategories(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateTextCategories(tx *sql.Tx) error {
	const key = "terminal_and_git_categories"
	var done bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM kv WHERE key=?)", key).Scan(&done); err != nil || done {
		return err
	}
	rows, err := tx.Query("SELECT id,content FROM items WHERE kind='text' AND category='text'")
	if err != nil {
		return err
	}
	type update struct {
		id       int64
		category string
	}
	var updates []update
	for rows.Next() {
		var id int64
		var content string
		if err := rows.Scan(&id, &content); err != nil {
			rows.Close()
			return err
		}
		if category := specialTextCategory(strings.TrimSpace(content)); category != "" {
			updates = append(updates, update{id, category})
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, next := range updates {
		if _, err := tx.Exec("UPDATE items SET category=? WHERE id=?", next.category, next.id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO kv(key,value) VALUES(?, '1')", key)
	return err
}

func preview(text string) string {
	for offset, count := 0, 0; offset < len(text); count++ {
		if count == 300 {
			return text[:offset]
		}
		_, width := utf8.DecodeRuneInString(text[offset:])
		offset += width
	}
	return text
}

func (s *Store) Capture(content Content, copiedAt time.Time, source string) error {
	return s.CaptureFrom(content, copiedAt, Source{Name: source})
}

func (s *Store) CaptureFrom(content Content, copiedAt time.Time, source Source) error {
	kind, text := content.Kind, content.Text
	category := kind
	var hash [32]byte
	switch kind {
	case "text":
		category = ClassifyText(text)
		hash = sha256.Sum256([]byte("text:" + text))
	case "file":
		hash = sha256.Sum256([]byte("file:" + text))
	case "image":
		cfg, err := png.DecodeConfig(bytes.NewReader(content.PNG))
		if err != nil {
			return err
		}
		text = fmt.Sprintf("Image %d×%d", cfg.Width, cfg.Height)
		hash = sha256.Sum256(content.PNG)
	default:
		return fmt.Errorf("unknown clipboard format %q", kind)
	}
	item := Upload{
		UUID: uuid.NewString(), Kind: kind, Category: category, Content: text,
		Hash: hex.EncodeToString(hash[:]), Created: copiedAt.UnixMilli(), SourceApp: source.Name,
	}
	s.files.Lock()
	defer s.files.Unlock()
	blob, err := s.prepareBlob(item, content.PNG)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO items(uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,source_path)
		VALUES(?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?, ''))
		ON CONFLICT(hash) DO UPDATE SET created=MAX(items.created,excluded.created),
			copied_at=excluded.copied_at, source_app=excluded.source_app, source_path=excluded.source_path
	`, item.UUID, kind, category, preview(text), text, blob, item.Hash, item.Created, item.Created, source.Name, source.Path)
	return err
}

func (s *Store) Snapshot(filter Filter) (Snapshot, error) {
	snapshot := Snapshot{Counts: make(map[string]int)}
	tx, err := s.db.Begin()
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`
		WITH matches AS (
			SELECT *, CASE WHEN ?1='' THEN 1 ELSE instr(lower(content),lower(?1)) END AS match_at
			FROM items WHERE (?2 IN ('','all') OR category=?2)
		)
		SELECT id,kind,category,
			CASE WHEN kind='image' OR match_at <= 1 THEN preview
				ELSE (CASE WHEN match_at > 25 THEN '…' ELSE '' END) ||
					substr(content, max(1,match_at-24), min(300, max(96,length(?1)+24))) END,
			COALESCE(blob,''),hash,COALESCE(copied_at,created),created,COALESCE(source_app,''),COALESCE(source_path,''),
			CASE WHEN kind='text' THEN length(CAST(content AS BLOB)) END,
			CASE WHEN kind='file' THEN length(content)-length(replace(content,char(10),''))+1 END,
			pinned,sync,synced FROM matches WHERE match_at > 0
		ORDER BY pinned DESC,created DESC,id DESC
	`, filter.Query, filter.Category)
	if err != nil {
		return Snapshot{}, err
	}
	for rows.Next() {
		var item Item
		var hash string
		if err := rows.Scan(&item.ID, &item.Kind, &item.Category, &item.Preview, &item.Blob, &hash,
			&item.CopiedAt, &item.ActivityAt, &item.SourceApp, &item.SourcePath, &item.SizeBytes, &item.FileCount,
			&item.Pinned, &item.Sync, &item.Synced); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		if item.Kind == "image" {
			item.Blob = s.blobPath(hash)
		}
		snapshot.Items = append(snapshot.Items, item)
	}
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}
	counts, err := tx.Query("SELECT category,count(*) FROM items GROUP BY category")
	if err != nil {
		return Snapshot{}, err
	}
	for counts.Next() {
		var category string
		var count int
		if err := counts.Scan(&category, &count); err != nil {
			counts.Close()
			return Snapshot{}, err
		}
		snapshot.Counts[category] = count
		snapshot.Counts["all"] += count
	}
	if err := counts.Err(); err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	for index := range snapshot.Items {
		item := &snapshot.Items[index]
		if item.Blob != "" {
			if stat, err := os.Stat(item.Blob); err == nil {
				item.SizeBytes = sql.NullInt64{Int64: stat.Size(), Valid: true}
			}
		}
	}
	return snapshot, nil
}

func (s *Store) Content(id int64) (Content, error) {
	s.files.Lock()
	defer s.files.Unlock()
	var item Content
	var hash string
	err := s.db.QueryRow("SELECT kind,content,hash FROM items WHERE id=?", id).Scan(&item.Kind, &item.Text, &hash)
	if err != nil {
		return Content{}, err
	}
	if item.Kind == "image" {
		item.PNG, err = os.ReadFile(s.blobPath(hash))
	}
	return item, err
}

func (s *Store) Touch(id int64) error {
	_, err := s.db.Exec("UPDATE items SET copied_at=COALESCE(copied_at,created),created=? WHERE id=?", time.Now().UnixMilli(), id)
	return err
}

func (s *Store) SetPinned(id int64, value bool) error {
	_, err := s.db.Exec("UPDATE items SET pinned=? WHERE id=?", value, id)
	return err
}

func (s *Store) SetSync(id int64, value bool) error {
	_, err := s.db.Exec("UPDATE items SET sync=? WHERE id=?", value, id)
	return err
}

func (s *Store) Delete(id int64) error {
	_, err := s.remove(id, "id=?", id)
	return err
}

func (s *Store) DeleteRemote(uuid string) (bool, error) {
	count, err := s.remove(0, "uuid=?", uuid)
	return count > 0, err
}

func (s *Store) Clear(keepPinned bool) error {
	condition := "1"
	if keepPinned {
		condition = "pinned=0"
	}
	_, err := s.remove(0, condition)
	return err
}

func (s *Store) Prune(keep int) error {
	_, err := s.remove(0, "pinned=0 AND id NOT IN (SELECT id FROM items WHERE pinned=0 ORDER BY created DESC,id DESC LIMIT ?)", keep)
	return err
}

func (s *Store) remove(propagateID int64, condition string, args ...any) (int, error) {
	s.files.Lock()
	defer s.files.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if propagateID != 0 {
		_, err = tx.Exec("INSERT OR IGNORE INTO pending_deletes SELECT uuid FROM items WHERE id=? AND (synced=1 OR uuid=?)", propagateID, s.uploads[propagateID])
		if err != nil {
			return 0, err
		}
	}
	rows, err := tx.Query("DELETE FROM items WHERE "+condition+" RETURNING kind,hash", args...)
	if err != nil {
		return 0, err
	}
	var paths []string
	deleted := 0
	for rows.Next() {
		var kind, hash string
		if err := rows.Scan(&kind, &hash); err != nil {
			rows.Close()
			return 0, err
		}
		deleted++
		if kind == "image" {
			if path := s.blobPath(hash); path != "" {
				paths = append(paths, path)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	var removeErr error
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			removeErr = errors.Join(removeErr, err)
		}
	}
	return deleted, removeErr
}

func (s *Store) PendingUploads(categories []string) ([]Upload, error) {
	rows, err := s.db.Query(`
		SELECT id,uuid,kind,category,content,hash,COALESCE(copied_at,created),COALESCE(source_app,''),sync
		FROM items WHERE synced=0 AND kind!='file'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Upload
	for rows.Next() {
		var item Upload
		var manual bool
		if err := rows.Scan(&item.ID, &item.UUID, &item.Kind, &item.Category, &item.Content,
			&item.Hash, &item.Created, &item.SourceApp, &manual); err != nil {
			return nil, err
		}
		if manual || slices.Contains(categories, item.Category) {
			result = append(result, item)
		}
	}
	return result, rows.Err()
}

func (s *Store) MarkUploaded(item Upload, status int, etag string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE items SET synced=? WHERE id=? AND uuid=?", status, item.ID, item.UUID); err != nil {
		return err
	}
	if err := setSeen(tx, item.UUID, etag); err != nil {
		return err
	}
	return tx.Commit()
}

// BeginUpload lets a concurrent explicit deletion queue the remote tombstone
// even before the network request has recorded its result.
func (s *Store) BeginUpload(item Upload) (func(), error) {
	s.files.Lock()
	defer s.files.Unlock()
	var exists bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND uuid=? AND synced=0)", item.ID, item.UUID).Scan(&exists)
	if err != nil || !exists {
		return nil, err
	}
	if s.uploads == nil {
		s.uploads = make(map[int64]string)
	}
	s.uploads[item.ID] = item.UUID
	return func() {
		s.files.Lock()
		delete(s.uploads, item.ID)
		s.files.Unlock()
	}, nil
}

func (s *Store) InsertRemote(item Upload, pngData []byte) (bool, error) {
	s.files.Lock()
	defer s.files.Unlock()
	var exists bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE uuid=? OR hash=?)", item.UUID, item.Hash).Scan(&exists); err != nil || exists {
		return false, err
	}
	blob, err := s.prepareBlob(item, pngData)
	if err != nil {
		return false, err
	}
	if item.Kind == "text" && item.Category == "text" {
		if category := specialTextCategory(strings.TrimSpace(item.Content)); category != "" {
			item.Category = category
		}
	}
	_, err = s.db.Exec(`
		INSERT INTO items(uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,sync,synced)
		VALUES(?,?,?,?,?,?,?,?,?,NULLIF(?,''),1,1)
	`, item.UUID, item.Kind, item.Category, preview(item.Content), item.Content, blob, item.Hash, item.Created, item.Created, item.SourceApp)
	return err == nil, err
}

func (s *Store) PendingDeletes() ([]string, error) {
	rows, err := s.db.Query("SELECT uuid FROM pending_deletes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) CompleteDelete(id, etag string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setSeen(tx, id, etag); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM pending_deletes WHERE uuid=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Seen(id, etag string) (bool, error) {
	if etag == "" {
		return false, nil
	}
	var seen bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM seen_remote WHERE uuid=? AND etag=?)", id, etag).Scan(&seen)
	return seen, err
}

type executor interface {
	Exec(string, ...any) (sql.Result, error)
}

func setSeen(db executor, id, etag string) error {
	if etag == "" {
		return nil
	}
	_, err := db.Exec("INSERT INTO seen_remote(uuid,etag) VALUES(?,?) ON CONFLICT(uuid) DO UPDATE SET etag=excluded.etag", id, etag)
	return err
}

func (s *Store) SetSeen(id, etag string) error { return setSeen(s.db, id, etag) }
