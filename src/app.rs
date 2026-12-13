use std::{
    collections::HashMap,
    fs,
    path::Path,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
        mpsc,
    },
    time::Duration,
};

use clipboard_rs::{Clipboard, ClipboardContext, RustImageData, common::RustImage};
use cpui::{App, AppControl, Bitmap, FontSet, FontSpec, Options, Ui, Waker, Window};

use crate::{
    clipboard_metadata,
    desktop::{self, Desktop, PasteTarget},
    panel::{self, Panel},
    panel_preview, s3,
    settings::{self, Appearance, Settings},
    settings_view::{self, SettingsView},
    store::{DeletedItem, Store},
    syncer,
    updates::{self, Updates},
    watcher,
};

pub struct AppState {
    pub store: Store,
    pub settings: Mutex<Settings>,
    pub last_paste_sequence: Mutex<Option<u64>>,
    pub images: Mutex<()>,
    pub sync_lock: Mutex<()>,
    pub sync_dirty: AtomicBool,
    pub sync_status: Mutex<syncer::Status>,
}

impl AppState {
    pub fn open(dir: &Path) -> Result<Arc<Self>, Box<dyn std::error::Error>> {
        fs::create_dir_all(dir.join("blobs"))?;
        let store = Store::open(&dir.join("clipboard.db"))?;
        let settings = store
            .get_kv("settings")
            .and_then(|value| serde_json::from_str::<Settings>(&value).ok())
            .unwrap_or_default()
            .sanitized();
        store.apply_sensitive_expiry(settings.sensitive_expiry_secs)?;
        Ok(Arc::new(Self {
            store,
            settings: Mutex::new(settings),
            last_paste_sequence: Mutex::new(None),
            images: Mutex::new(()),
            sync_lock: Mutex::new(()),
            sync_dirty: AtomicBool::new(false),
            sync_status: Mutex::default(),
        }))
    }

    fn save(&self, desktop: &mut Desktop, settings: Settings) -> Result<(), String> {
        let settings = settings.sanitized();
        let json = serde_json::to_string(&settings).map_err(|error| error.to_string())?;
        let old_hotkey = self.settings.lock().unwrap().hotkey.clone();
        desktop.register(&settings.hotkey)?;
        if let Err(error) = self.store.set_kv("settings", &json) {
            let _ = desktop.register(&old_hotkey);
            return Err(error.to_string());
        }
        let max = settings.max_items;
        let sensitive_expiry = settings.sensitive_expiry_secs;
        *self.settings.lock().unwrap() = settings;
        self.sync_dirty.store(true, Ordering::Relaxed);
        let _images = self.images.lock().unwrap();
        self.store
            .apply_sensitive_expiry(sensitive_expiry)
            .map_err(|error| error.to_string())?;
        self.store.prune(max).map_err(|error| error.to_string())
    }

    fn write_clipboard(&self, id: i64) -> Result<Option<u64>, String> {
        let (kind, content, blob) = self
            .store
            .content(id)
            .map_err(|error| error.to_string())?
            .ok_or("This history item is no longer available")?;
        let clipboard = ClipboardContext::new().map_err(|error| error.to_string())?;
        let mut sequence = self.last_paste_sequence.lock().unwrap();
        match kind.as_str() {
            "image" => {
                let path = blob.ok_or("This image is no longer available")?;
                let image = RustImageData::from_path(&path).map_err(|error| error.to_string())?;
                clipboard.set_image(image)
            }
            "file" => clipboard.set_files(content.lines().map(str::to_owned).collect()),
            _ => clipboard.set_text(content),
        }
        .map_err(|error| error.to_string())?;
        let written = clipboard_metadata::sequence();
        *sequence = written;
        drop(sequence);
        if let Err(error) = self.store.touch(id) {
            eprintln!("Could not update paste order: {error}");
        }
        Ok(written)
    }
}

pub enum Event {
    HistoryChanged,
    Update(updates::Outcome),
    Preview(uuid::Uuid, Result<panel_preview::Content, String>),
    Thumbnails(Vec<(i64, String, Option<Bitmap>)>),
    FinalizeDelete(uuid::Uuid),
    Hotkey(u32),
    TogglePanel,
    Settings,
    Quit,
    PasteReady(PasteTarget, Option<u64>, u8),
    ConnectionTest(Result<(), String>),
    SyncFinished(Result<syncer::Report, String>),
    Credential(Result<bool, String>),
    Error(String),
    DesktopError(String),
}

#[derive(Clone)]
pub struct Events {
    sender: mpsc::Sender<Event>,
    waker: Waker,
}

impl Events {
    pub fn send(&self, event: Event) {
        if self.sender.send(event).is_ok() {
            self.waker.wake();
        }
    }

    fn later(&self, event: Event, delay: Duration) {
        let events = self.clone();
        std::thread::spawn(move || {
            std::thread::sleep(delay);
            events.send(event);
        });
    }
}

pub struct DesktopApp {
    state: Arc<AppState>,
    desktop: Option<Desktop>,
    events: Option<Events>,
    receiver: mpsc::Receiver<Event>,
    panel: Panel,
    settings: Option<SettingsView>,
    target: Option<PasteTarget>,
    panel_error: Option<String>,
    updates: Updates,
    pending_deletes: HashMap<uuid::Uuid, DeletedItem>,
}

fn panel_window() -> Window {
    Window::named("clipboard")
}
fn settings_window() -> Window {
    Window::named("settings")
}

fn window_options(title: &str, appearance: &Appearance) -> Options {
    let families = |value: &str| {
        value
            .split(',')
            .map(|family| family.trim().trim_matches(['\'', '"']))
            .filter(|family| !family.is_empty())
            .map(|family| FontSpec::Name(family.to_owned()))
            .collect::<Vec<_>>()
    };
    let mut fonts = FontSet::default();
    fonts.ui = families(&appearance.font_ui);
    fonts.mono = families(&appearance.font_mono);
    let options = Options::new(title).centered().fonts(fonts);
    match Bitmap::from_png(include_bytes!("../icons/icon.png")) {
        Ok(icon) => options.icon(icon),
        Err(_) => options,
    }
}

impl DesktopApp {
    pub fn new(state: Arc<AppState>) -> Self {
        Self {
            state,
            desktop: None,
            events: None,
            receiver: mpsc::channel().1,
            panel: Panel::default(),
            settings: None,
            target: None,
            panel_error: None,
            updates: Updates::new(),
            pending_deletes: HashMap::new(),
        }
    }

    fn initialize(&mut self, app: &mut AppControl<'_>) {
        let (sender, receiver) = mpsc::channel();
        self.receiver = receiver;
        let events = Events {
            sender,
            waker: app.waker(),
        };
        desktop::setup();
        let mut desktop = Desktop::new(&events);
        let shortcut = self.state.settings.lock().unwrap().hotkey.clone();
        if let Err(error) = desktop.register(&shortcut) {
            let default = settings::default_hotkey();
            if default == shortcut || desktop.register(&default).is_err() {
                events.send(Event::Error(error));
            } else {
                self.state.settings.lock().unwrap().hotkey = default;
            }
        }
        watcher::spawn(self.state.clone(), events.clone());
        crate::expiry::spawn(self.state.clone(), events.clone());
        syncer::spawn(self.state.clone(), events.clone());
        self.desktop = Some(desktop);
        self.events = Some(events);
        self.check_updates(false);
    }

    fn show_settings(&mut self, app: &mut AppControl<'_>) {
        self.check_updates(false);
        app.close_window(panel_window());
        if app.windows().contains(&settings_window()) {
            app.focus_window(settings_window());
            return;
        }
        let settings = self.state.settings.lock().unwrap().clone();
        let mut view = SettingsView::new(settings.clone());
        view.notice = self.panel_error.clone();
        self.settings = Some(view);
        app.open_window(
            settings_window(),
            window_options("Settings", &settings.appearance)
                .size(600, 700)
                .min_size(520, 480),
        );
        app.focus_window(settings_window());
        let events = self.events.as_ref().unwrap().clone();
        std::thread::spawn(move || events.send(Event::Credential(Ok(s3::load_secret().is_some()))));
    }

    fn toggle_panel(&mut self, app: &mut AppControl<'_>) {
        if app.windows().contains(&panel_window()) {
            app.close_window(panel_window());
            return;
        }
        self.check_updates(false);
        self.target = PasteTarget::capture();
        let appearance = self.state.settings.lock().unwrap().appearance.clone();
        self.panel = Panel::new(appearance.clone(), self.panel_error.clone());
        app.open_window(
            panel_window(),
            window_options("Clipboard", &appearance)
                .size(600, 560)
                .resizable(false)
                .decorations(false)
                .always_on_top(true)
                .skip_taskbar(true)
                .transparent(true),
        );
        app.focus_window(panel_window());
    }

    fn panel_action(&mut self, ui: &mut Ui<'_>, action: panel::Action) -> Result<(), String> {
        match action {
            panel::Action::Close => ui.close_window(),
            panel::Action::Settings => self.events.as_ref().unwrap().send(Event::Settings),
            panel::Action::Preview(id) => {
                if let Some(request) = self.panel.open_preview(ui, id) {
                    let state = self.state.clone();
                    let events = self.events.as_ref().unwrap().clone();
                    std::thread::spawn(move || {
                        events.send(Event::Preview(
                            request,
                            panel_preview::load(&state.store, id),
                        ))
                    });
                }
            }
            panel::Action::Paste(id) => {
                let sequence = self.state.write_clipboard(id)?;
                ui.close_window();
                if let Some(target) = self.target {
                    self.events.as_ref().unwrap().later(
                        Event::PasteReady(target, sequence, 0),
                        Duration::from_millis(50),
                    );
                } else {
                    self.panel_error =
                        Some("Copied to clipboard. No previous app to paste into.".into());
                }
            }
            panel::Action::Flag(id, column, value) => {
                self.state
                    .store
                    .set_flag(id, column, value)
                    .map_err(|error| error.to_string())?;
                if column == "sync" {
                    self.state.sync_dirty.store(true, Ordering::Relaxed);
                }
                self.panel.invalidate();
            }
            panel::Action::Delete(id) => {
                let _images = self.state.images.lock().unwrap();
                let deleted = self
                    .state
                    .store
                    .delete(id)
                    .map_err(|error| error.to_string())?;
                if let Some(deleted) = deleted {
                    let undo_id = uuid::Uuid::new_v4();
                    self.pending_deletes.insert(undo_id, deleted);
                    self.panel.show_undo(undo_id, "Item deleted".into());
                    self.events
                        .as_ref()
                        .unwrap()
                        .later(Event::FinalizeDelete(undo_id), Duration::from_secs(6));
                }
                self.state.sync_dirty.store(true, Ordering::Relaxed);
                self.panel.invalidate();
            }
            panel::Action::UndoDelete(undo_id) => {
                let _images = self.state.images.lock().unwrap();
                if let Some(deleted) = self.pending_deletes.remove(&undo_id) {
                    self.state
                        .store
                        .restore_deleted(&deleted)
                        .map_err(|error| error.to_string())?;
                    self.state.sync_dirty.store(true, Ordering::Relaxed);
                    self.panel.invalidate();
                }
            }
        }
        Ok(())
    }

    fn settings_action(&mut self, action: settings_view::Action) -> Result<(), String> {
        let view = self.settings.as_mut().unwrap();
        let events = self.events.as_ref().unwrap().clone();
        match action {
            settings_view::Action::Save => {
                self.state
                    .save(self.desktop.as_mut().unwrap(), view.form.clone())?;
                view.form = self.state.settings.lock().unwrap().clone();
                if view.secret.is_empty() {
                    view.notice = Some("Settings saved".into());
                } else {
                    let secret = std::mem::take(&mut view.secret);
                    view.credential_busy = true;
                    std::thread::spawn(move || {
                        events.send(Event::Credential(s3::store_secret(&secret).map(|()| true)))
                    });
                }
                self.panel.invalidate();
            }
            settings_view::Action::RemoveSecret => {
                view.secret.clear();
                view.credential_busy = true;
                std::thread::spawn(move || {
                    events.send(Event::Credential(s3::store_secret("").map(|()| false)))
                });
            }
            settings_view::Action::Test => {
                view.testing = true;
                let config = view.form.s3.clone();
                let secret = (!view.secret.is_empty()).then(|| view.secret.clone());
                std::thread::spawn(move || {
                    let result = secret
                        .or_else(s3::load_secret)
                        .ok_or_else(|| "Enter an S3 secret key first".to_owned())
                        .and_then(|secret| s3::test(&config, &secret));
                    events.send(Event::ConnectionTest(result));
                });
            }
            settings_view::Action::Sync => {
                view.syncing = true;
                let state = self.state.clone();
                std::thread::spawn(move || {
                    let result = syncer::run_and_record(&events, &state);
                    events.send(Event::SyncFinished(result));
                });
            }
            settings_view::Action::Update(action) => match action {
                updates::Action::Check => self.check_updates(true),
                updates::Action::Download => {
                    let work = self.updates.download();
                    self.start_update(work);
                }
                updates::Action::Install => {
                    if view.form == *self.state.settings.lock().unwrap()
                        && view.secret.is_empty()
                        && !view.credential_busy
                    {
                        let work = self.updates.install();
                        self.start_update(work);
                    }
                }
                updates::Action::Releases => {
                    updates::view_releases().map_err(|error| error.to_string())?
                }
            },
            settings_view::Action::Clear(keep_pinned) => {
                let _images = self.state.images.lock().unwrap();
                self.state
                    .store
                    .clear(keep_pinned)
                    .map_err(|error| error.to_string())?;
                self.panel.invalidate();
                view.notice = Some("History cleared".into());
            }
        }
        Ok(())
    }

    fn check_updates(&mut self, manual: bool) {
        if manual
            || !self
                .state
                .settings
                .lock()
                .unwrap()
                .disable_auto_update_check
        {
            let work = self.updates.check(manual);
            self.start_update(work);
        }
    }

    fn start_update(&self, work: Option<impl FnOnce() -> updates::Outcome + Send + 'static>) {
        if let Some(work) = work {
            let events = self.events.as_ref().unwrap().clone();
            std::thread::spawn(move || events.send(Event::Update(work())));
        }
    }

    fn handle(&mut self, app: &mut AppControl<'_>, event: Event) {
        match event {
            Event::HistoryChanged => self.panel.invalidate(),
            Event::Preview(request, result) => {
                if let Some(preview) = &mut self.panel.preview {
                    preview.complete(request, result);
                }
            }
            Event::Update(outcome) => {
                let notify = matches!(outcome, updates::Outcome::Checked(true, Ok(Some(_))));
                if self.updates.complete(outcome) {
                    app.quit();
                } else if notify
                    && !self
                        .state
                        .settings
                        .lock()
                        .unwrap()
                        .disable_auto_update_check
                    && let Some(message) = self.updates.take_notification()
                {
                    updates::notify(&message);
                }
            }
            Event::Thumbnails(images) => {
                for (id, path, bitmap) in images {
                    self.panel.thumbnail_loaded(id, &path, bitmap);
                }
            }
            Event::FinalizeDelete(undo_id) => {
                self.panel.clear_undo(undo_id);
                let _images = self.state.images.lock().unwrap();
                if let Some(deleted) = self.pending_deletes.remove(&undo_id)
                    && let Err(error) = self.state.store.finalize_deleted(deleted)
                {
                    eprintln!("Could not remove deleted image: {error}");
                }
            }
            Event::Hotkey(id) => {
                if self
                    .desktop
                    .as_ref()
                    .is_some_and(|desktop| desktop.handles(id))
                    && !self.settings.as_ref().is_some_and(|view| view.recording)
                {
                    self.toggle_panel(app);
                }
            }
            Event::TogglePanel => self.toggle_panel(app),
            Event::Settings => self.show_settings(app),
            Event::Quit => app.quit(),
            Event::PasteReady(target, sequence, attempt) => {
                if sequence.is_some() && sequence != clipboard_metadata::sequence() {
                    return;
                }
                if target.is_focused() {
                    if let Err(error) = desktop::simulate_paste() {
                        self.panel_error = Some(format!(
                            "Copied to clipboard. Automatic paste failed: {error}"
                        ));
                    }
                } else if attempt < 10 {
                    if attempt == 0 {
                        target.activate();
                    }
                    self.events.as_ref().unwrap().later(
                        Event::PasteReady(target, sequence, attempt + 1),
                        Duration::from_millis(35),
                    );
                } else {
                    self.panel_error = Some(
                        "Copied to clipboard. Could not focus the original application.".into(),
                    );
                }
            }
            Event::ConnectionTest(result) => {
                if let Some(view) = &mut self.settings {
                    view.testing = false;
                    view.notice = Some(
                        result.map_or_else(|error| error, |()| "S3 connection succeeded".into()),
                    );
                }
            }
            Event::SyncFinished(result) => {
                if let Some(view) = &mut self.settings {
                    view.syncing = false;
                    view.notice =
                        Some(result.map_or_else(|error| error, |_| "Sync completed".into()));
                }
            }
            Event::Credential(result) => {
                if let Some(view) = &mut self.settings {
                    let changed = std::mem::take(&mut view.credential_busy);
                    match result {
                        Ok(present) => {
                            view.has_secret = present;
                            if changed {
                                view.notice = Some(
                                    if present {
                                        "Settings and secret saved"
                                    } else {
                                        "Secret removed"
                                    }
                                    .into(),
                                );
                            }
                        }
                        Err(error) => view.notice = Some(error),
                    }
                }
            }
            Event::Error(error) => {
                eprintln!("{error}");
                if let Some(view) = &mut self.settings {
                    view.notice = Some(error.clone());
                }
                self.panel_error = Some(error);
            }
            Event::DesktopError(error) => {
                eprintln!("{error}");
                self.panel_error = Some(error);
                self.show_settings(app);
            }
        }
    }
}

impl App for DesktopApp {
    fn update(&mut self, app: &mut AppControl<'_>) {
        if self.events.is_none() {
            self.initialize(app);
        }
        if !app.windows().contains(&settings_window()) {
            self.settings = None;
        }
        while let Ok(event) = self.receiver.try_recv() {
            self.handle(app, event);
        }
        if app.reopened() && app.windows().is_empty() {
            self.toggle_panel(app);
        }
    }

    fn ui(&mut self, ui: &mut Ui<'_>) {
        if ui.window() == panel_window() {
            if let Some(action) = self
                .panel
                .render(ui, &self.state.store, self.updates.available())
            {
                if let Err(error) = self.panel_action(ui, action) {
                    self.panel.notice = Some(error);
                }
                self.events.as_ref().unwrap().waker.wake();
            }
            let requests = self.panel.take_thumbnail_requests();
            if !requests.is_empty() {
                let events = self.events.as_ref().unwrap().clone();
                std::thread::spawn(move || {
                    events.send(Event::Thumbnails(
                        requests
                            .into_iter()
                            .map(|(id, path)| {
                                let bitmap = panel_preview::bitmap(&path, 72, 68);
                                (id, path, bitmap)
                            })
                            .collect(),
                    ));
                });
            }
        } else if let Some(view) = &mut self.settings {
            let status = self.state.sync_status.lock().unwrap().clone();
            let saved = self.state.settings.lock().unwrap().clone();
            if let Some(action) = view.render(ui, &status, &self.updates, &saved) {
                if let Err(error) = self.settings_action(action) {
                    self.settings.as_mut().unwrap().notice = Some(error);
                }
                self.events.as_ref().unwrap().waker.wake();
            }
        }
    }
}
