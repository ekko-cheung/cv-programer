use crate::app::{Event, Events};
use crate::{
    AppState, classify, clipboard_metadata,
    store::{NewItem, now_ms},
};
use clipboard_rs::{
    Clipboard, ClipboardContent, ClipboardContext, ClipboardHandler, ClipboardWatcher,
    ClipboardWatcherContext, ContentFormat, common::RustImage,
};
use sha2::{Digest, Sha256};
use std::sync::Arc;
#[cfg(target_os = "macos")]
use std::time::Duration;

const MAX_TEXT_BYTES: usize = 1 << 20;

pub fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

struct Handler {
    state: Arc<AppState>,
    events: Events,
    ctx: ClipboardContext,
}

impl Handler {
    fn read(&self) -> Option<ClipboardContent> {
        if self.ctx.has(ContentFormat::Files) {
            return self
                .ctx
                .get_files()
                .ok()
                .filter(|files| !files.is_empty())
                .map(ClipboardContent::Files);
        }
        if self.ctx.has(ContentFormat::Text) {
            return self
                .ctx
                .get_text()
                .ok()
                .filter(|text| !text.trim().is_empty() && text.len() <= MAX_TEXT_BYTES)
                .map(ClipboardContent::Text);
        }
        if self.ctx.has(ContentFormat::Image) {
            return self.ctx.get_image().ok().map(ClipboardContent::Image);
        }
        None
    }
}

fn capture(
    state: &AppState,
    data: ClipboardContent,
    copied_at: i64,
    source_app: Option<String>,
) -> Option<NewItem> {
    let (kind, category, content, blob, hash) = match data {
        ClipboardContent::Files(files) => {
            let content = files.join("\n");
            let hash = hex(&Sha256::digest(format!("file:{content}")));
            ("file", classify::FILE, content, None, hash)
        }
        ClipboardContent::Text(text) => {
            let hash = hex(&Sha256::digest(format!("text:{text}")));
            ("text", classify::classify_text(&text), text, None, hash)
        }
        ClipboardContent::Image(img) => {
            let (w, h) = img.get_size();
            let png = img.to_png().ok()?;
            let bytes = png.get_bytes();
            let hash = hex(&Sha256::digest(bytes));
            let path = state.store.write_blob(&hash, bytes).ok()?;
            (
                "image",
                classify::IMAGE,
                format!("Image {w}×{h}"),
                Some(path),
                hash,
            )
        }
        _ => return None,
    };
    Some(NewItem {
        kind,
        category,
        content,
        blob,
        hash,
        copied_at,
        source_app,
    })
}

impl ClipboardHandler for Handler {
    fn on_clipboard_change(&mut self) {
        let state = &self.state;
        let is_history_paste = || {
            // Match the clipboard change, so copying identical content in another app still counts.
            let last_paste = state.last_paste_sequence.lock().unwrap();
            last_paste.is_some() && *last_paste == clipboard_metadata::sequence()
        };
        if is_history_paste() {
            return;
        }
        let copied_at = now_ms();
        let source_app = clipboard_metadata::source_app();
        let Some(data) = self.read() else { return };
        if is_history_paste() {
            return;
        }
        let _images = state.images.lock().unwrap();
        let Some(item) = capture(state, data, copied_at, source_app) else {
            return;
        };
        let expiry = state.settings.lock().unwrap().sensitive_expiry_secs;
        if let Err(e) = state.store.upsert_with_expiry(item, expiry) {
            eprintln!("store error: {e}");
            return;
        }
        state
            .sync_dirty
            .store(true, std::sync::atomic::Ordering::Relaxed);
        if let Err(error) = state.store.prune(state.settings.lock().unwrap().max_items) {
            eprintln!("Could not prune history: {error}");
        }
        self.events.send(Event::HistoryChanged);
    }
}

pub fn spawn(state: Arc<AppState>, events: Events) {
    std::thread::spawn(move || {
        let Ok(ctx) = ClipboardContext::new() else {
            events.send(Event::Error("Could not monitor the clipboard".into()));
            return;
        };
        let handler = Handler {
            state,
            events: events.clone(),
            ctx,
        };
        #[cfg(target_os = "macos")]
        let watcher = ClipboardWatcherContext::new_with_interval(Duration::from_millis(300));
        #[cfg(not(target_os = "macos"))]
        let watcher = ClipboardWatcherContext::new();
        if let Ok(mut w) = watcher {
            w.add_handler(handler);
            w.start_watch();
        } else {
            events.send(Event::Error("Could not monitor the clipboard".into()));
        }
    });
}
