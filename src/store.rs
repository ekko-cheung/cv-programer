use rusqlite::{Connection, OptionalExtension, params};
use serde::Serialize;
use std::{
    io::Write,
    path::{Path, PathBuf},
    sync::Mutex,
};

pub struct Store {
    conn: Mutex<Connection>,
    blobs: PathBuf,
}

#[derive(Serialize)]
pub struct Item {
    pub id: i64,
    pub kind: String,
    pub category: String,
    pub preview: String,
    pub blob: Option<String>,
    pub copied_at: i64,
    pub activity_at: i64,
    pub source_app: Option<String>,
    pub size_bytes: Option<i64>,
    pub file_count: Option<i64>,
    pub pinned: bool,
    pub sync: bool,
    pub synced: i64,
    pub copies: i64,
}

/// An item as exchanged with the remote bucket.
pub struct Upload {
    pub id: i64,
    pub uuid: String,
    pub kind: String,
    pub category: String,
    pub content: String,
    pub blob: Option<String>,
    pub hash: String,
    pub created: i64,
    pub source_app: Option<String>,
}

pub struct NewItem {
    pub kind: &'static str,
    pub category: &'static str,
    pub content: String,
    pub blob: Option<String>,
    pub hash: String,
    pub copied_at: i64,
    pub source_app: Option<String>,
}

pub struct DeletedItem {
    id: i64,
    uuid: String,
    kind: String,
    category: String,
    preview: String,
    content: String,
    blob: Option<String>,
    hash: String,
    created: i64,
    copied_at: Option<i64>,
    source_app: Option<String>,
    pinned: i64,
    sync: i64,
    synced: i64,
    copies: i64,
    sensitive: bool,
    expires_at: Option<i64>,
}

const PREVIEW_CHARS: usize = 300;
pub fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

fn search_pattern(query: &str) -> String {
    format!(
        "%{}%",
        query
            .replace('\\', "\\\\")
            .replace('%', "\\%")
            .replace('_', "\\_")
    )
}

impl Store {
    pub fn open(path: &Path) -> rusqlite::Result<Self> {
        let blobs = path.with_file_name("blobs");
        let mut conn = Connection::open(path)?;
        conn.create_scalar_function(
            "history_category",
            3,
            rusqlite::functions::FunctionFlags::SQLITE_UTF8
                | rusqlite::functions::FunctionFlags::SQLITE_DETERMINISTIC,
            |ctx| {
                let category: String = ctx.get(0)?;
                let kind: String = ctx.get(1)?;
                if matches!(
                    category.as_str(),
                    "text" | "code" | "link" | "image" | "file"
                ) || kind != "text"
                {
                    return Ok(category);
                }
                Ok(crate::classify::classify_text(ctx.get_raw(2).as_str()?).to_owned())
            },
        )?;
        conn.create_scalar_function(
            "special_clip_category",
            1,
            rusqlite::functions::FunctionFlags::SQLITE_UTF8
                | rusqlite::functions::FunctionFlags::SQLITE_DETERMINISTIC,
            |ctx| Ok(crate::classify::special_category(ctx.get_raw(0).as_str()?)),
        )?;
        conn.create_scalar_function(
            "sensitive_clip",
            1,
            rusqlite::functions::FunctionFlags::SQLITE_UTF8
                | rusqlite::functions::FunctionFlags::SQLITE_DETERMINISTIC,
            |ctx| Ok(crate::classify::is_sensitive_text(ctx.get_raw(0).as_str()?) as i64),
        )?;
        conn.execute_batch(
            "PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA cache_size=-512;
             CREATE TABLE IF NOT EXISTS items(
               id INTEGER PRIMARY KEY,
               uuid TEXT NOT NULL,
               kind TEXT NOT NULL,
               category TEXT NOT NULL,
               preview TEXT NOT NULL,
               content TEXT NOT NULL,
               blob TEXT,
               hash TEXT NOT NULL UNIQUE,
               created INTEGER NOT NULL,
               pinned INTEGER NOT NULL DEFAULT 0,
               sync INTEGER NOT NULL DEFAULT 0,
               sensitive INTEGER NOT NULL DEFAULT 0,
               expires_at INTEGER
             );
             CREATE INDEX IF NOT EXISTS idx_items_created ON items(created DESC);
             CREATE TABLE IF NOT EXISTS kv(key TEXT PRIMARY KEY, value TEXT NOT NULL);
             CREATE TABLE IF NOT EXISTS pending_deletes(uuid TEXT PRIMARY KEY);
             CREATE TABLE IF NOT EXISTS seen_remote(uuid TEXT PRIMARY KEY, etag TEXT NOT NULL);",
        )?;
        // synced: 0 = not uploaded, 1 = uploaded (or pulled), 2 = skipped (too large / unreadable).
        let tx = conn.transaction()?;
        let has_column = |name: &str| {
            tx.query_row(
                "SELECT EXISTS(SELECT 1 FROM pragma_table_info('items') WHERE name=?1)",
                [name],
                |r| r.get::<_, bool>(0),
            )
        };
        if !has_column("synced")? {
            tx.execute(
                "ALTER TABLE items ADD COLUMN synced INTEGER NOT NULL DEFAULT 0",
                [],
            )?;
        }
        if !has_column("copies")? {
            tx.execute(
                "ALTER TABLE items ADD COLUMN copies INTEGER NOT NULL DEFAULT 1",
                [],
            )?;
        }
        if !has_column("source_app")? {
            tx.execute("ALTER TABLE items ADD COLUMN source_app TEXT", [])?;
        }
        if !has_column("copied_at")? {
            tx.execute("ALTER TABLE items ADD COLUMN copied_at INTEGER", [])?;
            tx.execute("UPDATE items SET copied_at=created", [])?;
        }
        if !has_column("sensitive")? {
            tx.execute(
                "ALTER TABLE items ADD COLUMN sensitive INTEGER NOT NULL DEFAULT 0",
                [],
            )?;
        }
        if !has_column("expires_at")? {
            tx.execute("ALTER TABLE items ADD COLUMN expires_at INTEGER", [])?;
        }
        if tx.execute(
            "INSERT OR IGNORE INTO kv VALUES ('sensitive_clip_sync_exclusion', '1')",
            [],
        )? == 1
        {
            tx.execute(
                "UPDATE items SET sensitive=1 WHERE kind='text' AND sensitive_clip(content)=1",
                [],
            )?;
            tx.execute(
                "INSERT OR IGNORE INTO pending_deletes(uuid)
                 SELECT uuid FROM items WHERE sensitive=1 AND synced=1",
                [],
            )?;
        }
        if tx.execute(
            "INSERT OR IGNORE INTO kv VALUES ('cpui_terminal_and_git_categories', '1')",
            [],
        )? == 1
        {
            tx.execute(
                "UPDATE items SET category=COALESCE(special_clip_category(content), category)
                        WHERE kind='text' AND category IN ('text','code')",
                [],
            )?;
        }
        if tx.execute(
            "INSERT OR IGNORE INTO kv VALUES ('cpui_commands_hashes_paths', '1')",
            [],
        )? == 1
        {
            tx.execute(
                "UPDATE items SET category=COALESCE(special_clip_category(content), category)
                 WHERE kind='text' AND category IN ('text','code')",
                [],
            )?;
        }
        tx.commit()?;
        Ok(Self {
            conn: Mutex::new(conn),
            blobs,
        })
    }

    fn blob_name(&self, hash: &str) -> Option<PathBuf> {
        (hash.len() == 64 && hash.bytes().all(|byte| byte.is_ascii_hexdigit()))
            .then(|| self.blobs.join(format!("{hash}.png")))
    }

    pub fn blob_path(&self, hash: &str) -> Option<String> {
        let path = self.blob_name(hash)?;
        let metadata = std::fs::symlink_metadata(&path).ok()?;
        metadata
            .is_file()
            .then(|| path.to_string_lossy().into_owned())
    }

    pub fn write_blob(&self, hash: &str, png: &[u8]) -> std::io::Result<String> {
        let path = self
            .blob_name(hash)
            .ok_or(std::io::ErrorKind::InvalidInput)?;
        if let Some(path) = self.blob_path(hash) {
            return Ok(path);
        }
        let mut file = tempfile::NamedTempFile::new_in(&self.blobs)?;
        file.write_all(png)?;
        match file.persist_noclobber(&path) {
            Ok(_) => Ok(path.to_string_lossy().into_owned()),
            Err(error) if error.error.kind() == std::io::ErrorKind::AlreadyExists => {
                self.blob_path(hash).ok_or(error.error)
            }
            Err(error) => Err(error.error),
        }
    }

    fn remove_blob(&self, hash: &str) {
        if let Some(path) = self.blob_path(hash) {
            let _ = std::fs::remove_file(path);
        }
    }

    /// Inserts a new item, or bumps an existing one with the same hash to the top.
    #[cfg(test)]
    pub fn upsert(&self, it: NewItem) -> rusqlite::Result<()> {
        self.upsert_with_expiry(it, 0)
    }

    pub fn upsert_with_expiry(
        &self,
        it: NewItem,
        sensitive_expiry_secs: u64,
    ) -> rusqlite::Result<()> {
        let sensitive = it.kind == "text" && crate::classify::is_sensitive_text(&it.content);
        let expires_at = sensitive_expiry_secs
            .checked_mul(1000)
            .and_then(|ttl| i64::try_from(ttl).ok())
            .filter(|_| sensitive)
            .map(|ttl| it.copied_at.saturating_add(ttl));
        let c = self.conn.lock().unwrap();
        let bumped = c.execute(
            "UPDATE items SET created=MAX(created,?1), copied_at=MAX(COALESCE(copied_at,created),?1), source_app=CASE WHEN ?1>=COALESCE(copied_at,created) THEN COALESCE(?2,source_app) ELSE source_app END, copies=copies+1, sensitive=?3, expires_at=?4 WHERE hash=?5",
            params![it.copied_at, it.source_app, sensitive, expires_at, it.hash],
        )?;
        if bumped == 0 {
            let preview: String = it.content.chars().take(PREVIEW_CHARS).collect();
            c.execute(
                "INSERT INTO items(uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,sensitive,expires_at)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?8,?9,?10,?11)",
                params![uuid::Uuid::new_v4().to_string(), it.kind, it.category, preview, it.content, it.blob, it.hash, it.copied_at, it.source_app, sensitive, expires_at],
            )?;
        }
        Ok(())
    }

    pub fn list(
        &self,
        category: Option<&str>,
        query: &str,
        limit: i64,
    ) -> rusqlite::Result<Vec<Item>> {
        let c = self.conn.lock().unwrap();
        let like = search_pattern(query);
        let mut st = c.prepare(
            "SELECT id, kind, history_category(category,kind,content),
                    CASE WHEN ?4='' THEN preview
                         WHEN instr(lower(content),lower(?4))>0 THEN
                             (CASE WHEN instr(lower(content),lower(?4))>61 THEN '…' ELSE '' END)
                             || substr(content,MAX(1,instr(lower(content),lower(?4))-60),MAX(220,length(?4)+120))
                             || (CASE WHEN instr(lower(content),lower(?4))+length(?4)+60<length(content) THEN '…' ELSE '' END)
                         ELSE preview END,
                    hash, COALESCE(copied_at,created), source_app,
                    CASE WHEN kind='text' THEN length(CAST(content AS BLOB)) END,
                    CASE WHEN kind='file' THEN length(content)-length(replace(content,char(10),''))+1 END,
                    pinned, sync, created, synced, copies
               FROM items WHERE (?1 IS NULL OR history_category(category,kind,content)=?1) AND content LIKE ?2 ESCAPE '\\'
              ORDER BY pinned DESC, created DESC LIMIT ?3",
        )?;
        let rows = st.query_map(params![category, like, limit, query], |r| {
            Ok(Item {
                id: r.get(0)?,
                kind: r.get(1)?,
                category: r.get(2)?,
                preview: r.get(3)?,
                blob: if r.get_ref(1)?.as_str()? == "image" {
                    self.blob_path(r.get_ref(4)?.as_str()?)
                } else {
                    None
                },
                copied_at: r.get(5)?,
                activity_at: r.get(11)?,
                source_app: r.get(6)?,
                size_bytes: r.get(7)?,
                file_count: r.get(8)?,
                pinned: r.get::<_, i64>(9)? != 0,
                sync: r.get::<_, i64>(10)? != 0,
                synced: r.get(12)?,
                copies: r.get(13)?,
            })
        })?;
        let mut items = rows.collect::<rusqlite::Result<Vec<_>>>()?;
        drop(st);
        drop(c);
        for item in &mut items {
            if item.kind == "image" {
                item.size_bytes = item
                    .blob
                    .as_deref()
                    .and_then(|path| std::fs::metadata(path).ok())
                    .and_then(|metadata| i64::try_from(metadata.len()).ok());
            }
        }
        Ok(items)
    }

    /// Returns (kind, full content, blob path) for an item.
    pub fn content(&self, id: i64) -> rusqlite::Result<Option<(String, String, Option<String>)>> {
        let c = self.conn.lock().unwrap();
        c.query_row(
            "SELECT kind, content, hash FROM items WHERE id=?1",
            [id],
            |r| {
                Ok((
                    r.get(0)?,
                    r.get(1)?,
                    if r.get_ref(0)?.as_str()? == "image" {
                        self.blob_path(r.get_ref(2)?.as_str()?)
                    } else {
                        None
                    },
                ))
            },
        )
        .optional()
    }

    pub fn touch(&self, id: i64) -> rusqlite::Result<()> {
        self.conn.lock().unwrap().execute(
            "UPDATE items SET copied_at=COALESCE(copied_at,created), created=?1 WHERE id=?2",
            params![now_ms(), id],
        )?;
        Ok(())
    }

    pub fn delete(&self, id: i64) -> rusqlite::Result<Option<DeletedItem>> {
        let mut c = self.conn.lock().unwrap();
        let tx = c.transaction()?;
        let row: Option<DeletedItem> = tx
            .query_row(
                "SELECT id, uuid, kind, category, preview, content, blob, hash, created,
                        copied_at, source_app, pinned, sync, synced, copies, sensitive, expires_at
                   FROM items WHERE id=?1",
                [id],
                |row| {
                    Ok(DeletedItem {
                        id: row.get(0)?,
                        uuid: row.get(1)?,
                        kind: row.get(2)?,
                        category: row.get(3)?,
                        preview: row.get(4)?,
                        content: row.get(5)?,
                        blob: row.get(6)?,
                        hash: row.get(7)?,
                        created: row.get(8)?,
                        copied_at: row.get(9)?,
                        source_app: row.get(10)?,
                        pinned: row.get(11)?,
                        sync: row.get(12)?,
                        synced: row.get(13)?,
                        copies: row.get(14)?,
                        sensitive: row.get::<_, i64>(15)? != 0,
                        expires_at: row.get(16)?,
                    })
                },
            )
            .optional()?;
        let Some(item) = row else {
            return Ok(None);
        };
        if item.synced == 1 {
            // Tell the bucket (and other devices) about the deletion on the next sync.
            tx.execute(
                "INSERT OR IGNORE INTO pending_deletes(uuid) VALUES(?1)",
                [&item.uuid],
            )?;
        }
        tx.execute("DELETE FROM items WHERE id=?1", [id])?;
        tx.commit()?;
        Ok(Some(item))
    }

    pub fn restore_deleted(&self, item: &DeletedItem) -> rusqlite::Result<()> {
        let mut c = self.conn.lock().unwrap();
        let tx = c.transaction()?;
        let already_restored: bool = tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM items WHERE uuid=?1 OR hash=?2)",
            params![item.uuid, item.hash],
            |row| row.get(0),
        )?;
        if already_restored {
            tx.execute("DELETE FROM pending_deletes WHERE uuid=?1", [&item.uuid])?;
            tx.commit()?;
            return Ok(());
        }
        let id_is_free: bool = tx.query_row(
            "SELECT NOT EXISTS(SELECT 1 FROM items WHERE id=?1)",
            [item.id],
            |row| row.get(0),
        )?;
        let synced = item.synced == 1;
        let sync = item.sync != 0 || synced;
        let restored = if id_is_free {
            tx.execute(
                "INSERT INTO items(id,uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,pinned,sync,synced,copies,sensitive,expires_at)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17)",
                params![
                    item.id, item.uuid, item.kind, item.category, item.preview, item.content,
                    item.blob, item.hash, item.created, item.copied_at, item.source_app,
                    item.pinned, sync, if synced { 0 } else { item.synced }, item.copies,
                    item.sensitive, item.expires_at,
                ],
            )?
        } else {
            tx.execute(
                "INSERT INTO items(uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,pinned,sync,synced,copies,sensitive,expires_at)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16)",
                params![
                    item.uuid, item.kind, item.category, item.preview, item.content,
                    item.blob, item.hash, item.created, item.copied_at, item.source_app,
                    item.pinned, sync, if synced { 0 } else { item.synced }, item.copies,
                    item.sensitive, item.expires_at,
                ],
            )?
        };
        tx.execute("DELETE FROM pending_deletes WHERE uuid=?1", [&item.uuid])?;
        if restored > 0 && synced {
            tx.execute("DELETE FROM seen_remote WHERE uuid=?1", [&item.uuid])?;
        }
        tx.commit()?;
        Ok(())
    }

    pub fn finalize_deleted(&self, item: DeletedItem) -> rusqlite::Result<()> {
        if item.kind == "image" {
            let c = self.conn.lock().unwrap();
            let referenced = c.query_row(
                "SELECT EXISTS(SELECT 1 FROM items WHERE hash=?1)",
                [&item.hash],
                |row| row.get::<_, bool>(0),
            )?;
            drop(c);
            if !referenced {
                self.remove_blob(&item.hash);
            }
        }
        Ok(())
    }

    pub fn set_flag(&self, id: i64, column: &str, value: bool) -> rusqlite::Result<()> {
        let col = match column {
            "pinned" => "pinned",
            "sync" => "sync",
            _ => return Ok(()),
        };
        self.conn.lock().unwrap().execute(
            &format!("UPDATE items SET {col}=?1 WHERE id=?2"),
            params![value as i64, id],
        )?;
        Ok(())
    }

    pub fn counts(&self, query: &str) -> rusqlite::Result<Vec<(String, i64)>> {
        let c = self.conn.lock().unwrap();
        let mut st = c.prepare("SELECT history_category(category,kind,content) AS display_category, COUNT(*) FROM items WHERE content LIKE ?1 ESCAPE '\\' GROUP BY display_category")?;
        let rows = st.query_map([search_pattern(query)], |r| Ok((r.get(0)?, r.get(1)?)))?;
        rows.collect()
    }

    /// Keeps pinned items plus the newest `keep` others; removes orphaned blobs.
    pub fn prune(&self, keep: i64) -> rusqlite::Result<()> {
        let c = self.conn.lock().unwrap();
        let sql = "FROM items WHERE pinned=0 AND id NOT IN (SELECT id FROM items WHERE pinned=0 ORDER BY created DESC LIMIT ?1)";
        let blobs: Vec<String> = {
            let mut st = c.prepare(&format!("SELECT hash {sql} AND kind='image'"))?;
            st.query_map([keep], |r| r.get(0))?
                .collect::<Result<_, _>>()?
        };
        c.execute(&format!("DELETE {sql}"), [keep])?;
        for hash in blobs {
            self.remove_blob(&hash);
        }
        Ok(())
    }

    pub fn apply_sensitive_expiry(&self, ttl_secs: u64) -> rusqlite::Result<()> {
        if ttl_secs == 0 {
            return Ok(());
        }
        let ttl_ms = i64::try_from(ttl_secs.saturating_mul(1000)).unwrap_or(i64::MAX);
        self.conn.lock().unwrap().execute(
            "UPDATE items SET expires_at=COALESCE(copied_at,created)+?1
             WHERE sensitive=1 AND expires_at IS NULL",
            [ttl_ms],
        )?;
        Ok(())
    }

    pub fn next_expiry_at(&self) -> rusqlite::Result<Option<i64>> {
        self.conn.lock().unwrap().query_row(
            "SELECT MIN(expires_at) FROM items WHERE expires_at IS NOT NULL",
            [],
            |row| row.get(0),
        )
    }

    /// Deletes all expired clips and creates sync tombstones for items already uploaded.
    pub fn delete_expired(&self, now: i64) -> rusqlite::Result<usize> {
        let mut c = self.conn.lock().unwrap();
        let tx = c.transaction()?;
        let rows = {
            let mut st = tx.prepare(
                "SELECT id,uuid,kind,hash,synced FROM items
                 WHERE expires_at IS NOT NULL AND expires_at<=?1",
            )?;
            st.query_map([now], |row| {
                Ok((
                    row.get::<_, i64>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, String>(2)?,
                    row.get::<_, String>(3)?,
                    row.get::<_, i64>(4)?,
                ))
            })?
            .collect::<rusqlite::Result<Vec<_>>>()?
        };
        for (id, uuid, _, _, synced) in &rows {
            if *synced == 1 {
                tx.execute(
                    "INSERT OR IGNORE INTO pending_deletes(uuid) VALUES(?1)",
                    [uuid],
                )?;
            }
            tx.execute("DELETE FROM items WHERE id=?1", [id])?;
        }
        tx.commit()?;

        let mut blobs = Vec::new();
        for (_, _, kind, hash, _) in &rows {
            if kind == "image" {
                blobs.push(hash.as_str());
            }
        }
        for hash in blobs {
            let referenced: bool = c.query_row(
                "SELECT EXISTS(SELECT 1 FROM items WHERE hash=?1)",
                [hash],
                |row| row.get(0),
            )?;
            if !referenced {
                self.remove_blob(hash);
            }
        }
        Ok(rows.len())
    }

    pub fn get_kv(&self, key: &str) -> Option<String> {
        let c = self.conn.lock().unwrap();
        c.query_row("SELECT value FROM kv WHERE key=?1", [key], |r| r.get(0))
            .optional()
            .ok()
            .flatten()
    }

    pub fn set_kv(&self, key: &str, value: &str) -> rusqlite::Result<()> {
        self.conn.lock().unwrap().execute(
            "INSERT INTO kv(key,value) VALUES(?1,?2) ON CONFLICT(key) DO UPDATE SET value=?2",
            params![key, value],
        )?;
        Ok(())
    }

    /// Deletes history (optionally keeping pinned items); removes orphaned blobs.
    pub fn clear(&self, keep_pinned: bool) -> rusqlite::Result<()> {
        let c = self.conn.lock().unwrap();
        let cond = if keep_pinned { "WHERE pinned=0" } else { "" };
        let blobs: Vec<String> = {
            let mut st = c.prepare(&format!(
                "SELECT hash FROM items {cond} {} kind='image'",
                if keep_pinned { "AND" } else { "WHERE" }
            ))?;
            st.query_map([], |r| r.get(0))?.collect::<Result<_, _>>()?
        };
        c.execute(&format!("DELETE FROM items {cond}"), [])?;
        for hash in blobs {
            self.remove_blob(&hash);
        }
        Ok(())
    }

    // ---- sync support ----

    pub fn pending_uploads(&self, categories: &[String]) -> rusqlite::Result<Vec<Upload>> {
        let c = self.conn.lock().unwrap();
        let mut sql = String::from(
            "SELECT id, uuid, kind, history_category(category,kind,content), content, hash, COALESCE(copied_at,created), source_app FROM items WHERE synced=0 AND sensitive=0 AND kind!='file' AND (sync=1",
        );
        if !categories.is_empty() {
            sql.push_str(&format!(
                " OR history_category(category,kind,content) IN ({})",
                vec!["?"; categories.len()].join(",")
            ));
        }
        sql.push(')');
        let mut st = c.prepare(&sql)?;
        let rows = st.query_map(rusqlite::params_from_iter(categories.iter()), |r| {
            Ok(Upload {
                id: r.get(0)?,
                uuid: r.get(1)?,
                kind: r.get(2)?,
                category: r.get(3)?,
                content: r.get(4)?,
                blob: if r.get_ref(2)?.as_str()? == "image" {
                    self.blob_path(r.get_ref(5)?.as_str()?)
                } else {
                    None
                },
                hash: r.get(5)?,
                created: r.get(6)?,
                source_app: r.get(7)?,
            })
        })?;
        rows.collect()
    }

    pub fn set_synced(&self, id: i64, state: i64) -> rusqlite::Result<()> {
        self.conn
            .lock()
            .unwrap()
            .execute("UPDATE items SET synced=?1 WHERE id=?2", params![state, id])?;
        Ok(())
    }

    /// Adds an item pulled from the bucket. Returns false if it (or identical content) already exists.
    #[cfg(test)]
    pub fn insert_remote(&self, it: &Upload) -> rusqlite::Result<bool> {
        self.insert_remote_with_expiry(it, 0)
    }

    pub fn insert_remote_with_expiry(
        &self,
        it: &Upload,
        sensitive_expiry_secs: u64,
    ) -> rusqlite::Result<bool> {
        let c = self.conn.lock().unwrap();
        let exists: bool = c.query_row(
            "SELECT EXISTS(SELECT 1 FROM items WHERE uuid=?1)",
            [&it.uuid],
            |r| r.get(0),
        )?;
        if exists {
            return Ok(false);
        }
        let preview: String = it.content.chars().take(PREVIEW_CHARS).collect();
        let sensitive = it.kind == "text" && crate::classify::is_sensitive_text(&it.content);
        let expires_at = sensitive_expiry_secs
            .checked_mul(1000)
            .and_then(|ttl| i64::try_from(ttl).ok())
            .filter(|_| sensitive)
            .map(|ttl| it.created.saturating_add(ttl));
        let n = c.execute(
            "INSERT OR IGNORE INTO items(uuid,kind,category,preview,content,blob,hash,created,copied_at,source_app,sync,synced,sensitive,expires_at)
             VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?8,?9,1,1,?10,?11)",
            params![it.uuid, it.kind, it.category, preview, it.content, it.blob, it.hash, it.created, it.source_app, sensitive, expires_at],
        )?;
        Ok(n > 0)
    }

    /// Removes an item because it was deleted elsewhere. Outer `Some` means a row existed.
    pub fn delete_by_uuid(&self, uuid: &str) -> rusqlite::Result<bool> {
        let c = self.conn.lock().unwrap();
        let row: Option<Option<String>> = c
            .query_row(
                "SELECT CASE WHEN kind='image' THEN hash END FROM items WHERE uuid=?1",
                [uuid],
                |r| r.get(0),
            )
            .optional()?;
        if row.is_some() {
            c.execute("DELETE FROM items WHERE uuid=?1", [uuid])?;
        }
        if let Some(Some(ref hash)) = row {
            self.remove_blob(hash);
        }
        Ok(row.is_some())
    }

    pub fn pending_deletes(&self) -> rusqlite::Result<Vec<String>> {
        let c = self.conn.lock().unwrap();
        let mut st = c.prepare("SELECT uuid FROM pending_deletes")?;
        let rows = st.query_map([], |r| r.get(0))?;
        rows.collect()
    }

    pub fn clear_pending_delete(&self, uuid: &str) -> rusqlite::Result<()> {
        self.conn
            .lock()
            .unwrap()
            .execute("DELETE FROM pending_deletes WHERE uuid=?1", [uuid])?;
        Ok(())
    }

    pub fn seen_etag(&self, uuid: &str) -> Option<String> {
        let c = self.conn.lock().unwrap();
        c.query_row("SELECT etag FROM seen_remote WHERE uuid=?1", [uuid], |r| {
            r.get(0)
        })
        .optional()
        .ok()
        .flatten()
    }

    pub fn set_seen(&self, uuid: &str, etag: &str) -> rusqlite::Result<()> {
        self.conn.lock().unwrap().execute(
            "INSERT INTO seen_remote(uuid,etag) VALUES(?1,?2) ON CONFLICT(uuid) DO UPDATE SET etag=?2",
            params![uuid, etag],
        )?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_store(name: &str) -> Store {
        let p = std::env::temp_dir().join(format!("cvp-{name}-{}.db", std::process::id()));
        let _ = std::fs::remove_file(&p);
        Store::open(&p).unwrap()
    }

    fn text(content: &str, category: &'static str) -> NewItem {
        NewItem {
            kind: "text",
            category,
            content: content.into(),
            blob: None,
            hash: format!("h-{content}"),
            copied_at: now_ms(),
            source_app: None,
        }
    }

    #[test]
    fn copy_metadata_survives_paste_and_updates_on_recopy() {
        let s = temp_store("copy-metadata");
        let content = "汉é".repeat(200);
        s.upsert(NewItem {
            copied_at: 100,
            source_app: Some("Editor".into()),
            ..text(&content, "text")
        })
        .unwrap();
        let mut items = s.list(None, "", 10).unwrap();
        let first = items.pop().unwrap();
        s.set_flag(first.id, "pinned", true).unwrap();
        s.touch(first.id).unwrap();
        let pasted = s.list(None, "", 10).unwrap().pop().unwrap();
        assert_eq!(pasted.copied_at, 100);
        assert_eq!(pasted.source_app.as_deref(), Some("Editor"));
        assert_eq!(pasted.size_bytes, Some(content.len() as i64));
        assert_eq!(pasted.preview.chars().count(), PREVIEW_CHARS);

        s.upsert(NewItem {
            copied_at: 200,
            source_app: Some("Browser".into()),
            ..text(&content, "text")
        })
        .unwrap();
        let mut items = s.list(None, "", 10).unwrap();
        assert_eq!(items.len(), 1);
        let copied = items.pop().unwrap();
        assert_eq!(copied.id, first.id);
        assert!(copied.pinned);
        assert_eq!(copied.copied_at, 200);
        assert_eq!(copied.source_app.as_deref(), Some("Browser"));
        let upload = s.pending_uploads(&["text".into()]).unwrap().pop().unwrap();
        assert_eq!(upload.created, 200);
        assert_eq!(upload.source_app.as_deref(), Some("Browser"));
    }

    #[test]
    fn migrates_copy_metadata_for_existing_history() {
        let path = std::env::temp_dir().join(format!("cvp-legacy-{}.db", uuid::Uuid::new_v4()));
        let s = Store::open(&path).unwrap();
        s.upsert(NewItem {
            copied_at: 123,
            ..text("old item", "text")
        })
        .unwrap();
        s.conn.lock().unwrap().execute_batch(
            "ALTER TABLE items DROP COLUMN source_app; ALTER TABLE items DROP COLUMN copied_at;",
        ).unwrap();
        drop(s);

        let s = Store::open(&path).unwrap();
        let id = s.list(None, "", 10).unwrap()[0].id;
        s.touch(id).unwrap();
        let item = s.list(None, "", 10).unwrap().pop().unwrap();
        assert_eq!(item.source_app, None);
        assert_eq!(item.copied_at, 123);
        assert_eq!(item.size_bytes, Some(8));
        drop(s);
        std::fs::remove_file(path).unwrap();
    }

    #[test]
    fn reclassifies_clips_copied_after_the_old_viva_migration() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("clipboard.db");
        let store = Store::open(&path).unwrap();
        store
            .upsert(text("git@example.com:team/project.git", "text"))
            .unwrap();
        store
            .upsert(text("go: downloading example.com/module v1.2.3", "text"))
            .unwrap();
        store
            .conn
            .lock()
            .unwrap()
            .execute(
                "DELETE FROM kv WHERE key='cpui_terminal_and_git_categories'",
                [],
            )
            .unwrap();
        store.set_kv("terminal_and_git_categories", "1").unwrap();
        drop(store);
        let store = Store::open(&path).unwrap();
        assert_eq!(store.list(Some("link"), "", 10).unwrap().len(), 1);
        assert_eq!(store.list(Some("code"), "", 10).unwrap().len(), 1);
    }

    #[test]
    fn reports_image_blob_size() {
        let dir = tempfile::tempdir().unwrap();
        let s = Store::open(&dir.path().join("clipboard.db")).unwrap();
        std::fs::create_dir(&s.blobs).unwrap();
        let hash = "a".repeat(64);
        let path = s.write_blob(&hash, &[0; 128]).unwrap();
        s.upsert(NewItem {
            kind: "image",
            category: "image",
            content: "Image 10×10".into(),
            blob: Some(path.clone()),
            hash,
            copied_at: 123,
            source_app: Some("Preview".into()),
        })
        .unwrap();
        let image = s.list(None, "", 10).unwrap().pop().unwrap();
        assert_eq!(image.size_bytes, Some(128));
        assert_eq!(image.source_app.as_deref(), Some("Preview"));
        std::fs::remove_file(path).unwrap();
        assert_eq!(s.list(None, "", 10).unwrap()[0].size_bytes, None);
    }

    #[test]
    fn uploads_follow_categories_and_flags() {
        let s = temp_store("uploads");
        s.upsert(text("a code", "code")).unwrap();
        s.upsert(text("a note", "text")).unwrap();
        s.upsert(NewItem {
            kind: "file",
            category: "file",
            content: "/x\n/y".into(),
            blob: None,
            hash: "hf".into(),
            copied_at: now_ms(),
            source_app: None,
        })
        .unwrap();

        let cats = vec!["code".to_string()];
        let up = s.pending_uploads(&cats).unwrap();
        assert_eq!(up.len(), 1);
        assert_eq!(up[0].content, "a code");

        // Flagging an item with ☁ includes it; files are never uploaded.
        let note = s.list(Some("text"), "", 10).unwrap()[0].id;
        s.set_flag(note, "sync", true).unwrap();
        assert_eq!(s.pending_uploads(&cats).unwrap().len(), 2);
        let file = s.list(Some("file"), "", 10).unwrap().pop().unwrap();
        assert_eq!(file.file_count, Some(2));
        s.set_flag(file.id, "sync", true).unwrap();
        assert_eq!(s.pending_uploads(&[]).unwrap().len(), 1);

        s.set_synced(up[0].id, 1).unwrap();
        assert_eq!(s.pending_uploads(&cats).unwrap().len(), 1);
    }

    #[test]
    fn remote_insert_dedups_and_deletes_become_tombstones() {
        let s = temp_store("remote");
        let remote = Upload {
            id: 0,
            uuid: "u1".into(),
            kind: "text".into(),
            category: "text".into(),
            content: "hi".into(),
            blob: None,
            hash: "hh".into(),
            created: 1,
            source_app: Some("Editor".into()),
        };
        assert!(s.insert_remote(&remote).unwrap());
        assert!(!s.insert_remote(&remote).unwrap(), "same uuid is ignored");
        let same_hash = Upload {
            uuid: "u2".into(),
            ..remote
        };
        assert!(
            !s.insert_remote(&same_hash).unwrap(),
            "same content is ignored"
        );

        // A pulled item is marked synced, so deleting it queues a tombstone.
        let item = s.list(None, "", 10).unwrap().pop().unwrap();
        assert_eq!(item.source_app.as_deref(), Some("Editor"));
        assert_eq!(item.copied_at, 1);
        s.delete(item.id).unwrap();
        assert_eq!(s.pending_deletes().unwrap(), vec!["u1".to_string()]);

        // An item that was never uploaded leaves nothing to propagate.
        s.upsert(text("local only", "text")).unwrap();
        let id = s.list(None, "", 10).unwrap()[0].id;
        s.delete(id).unwrap();
        assert_eq!(s.pending_deletes().unwrap().len(), 1);
    }

    #[test]
    fn remote_delete_removes_local_without_tombstone() {
        let s = temp_store("tomb");
        let remote = Upload {
            id: 0,
            uuid: "u9".into(),
            kind: "text".into(),
            category: "text".into(),
            content: "bye".into(),
            blob: None,
            hash: "hb".into(),
            created: 1,
            source_app: None,
        };
        s.insert_remote(&remote).unwrap();
        assert!(s.delete_by_uuid("u9").unwrap());
        assert!(!s.delete_by_uuid("u9").unwrap());
        assert!(s.pending_deletes().unwrap().is_empty());
    }
}
