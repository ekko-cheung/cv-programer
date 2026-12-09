use std::collections::{HashMap, HashSet};

use cpui::{Bitmap, FontKind, Key, Shortcut, Ui};

use crate::{
    desktop,
    settings::Appearance,
    store::{Item, Store},
};

const CATEGORIES: [(&str, &str); 6] = [
    ("", "All"),
    ("text", "Text"),
    ("code", "Code"),
    ("link", "Links"),
    ("image", "Images"),
    ("file", "Files"),
];

pub enum Action {
    Close,
    Settings,
    Paste(i64),
    Flag(i64, &'static str, bool),
    Delete(i64),
}

#[derive(Default)]
pub struct Panel {
    appearance: Appearance,
    glass: Option<bool>,
    query: String,
    category: usize,
    items: Vec<Item>,
    counts: HashMap<String, i64>,
    thumbnails: HashMap<i64, Option<Bitmap>>,
    selection: usize,
    focused_once: bool,
    pointer: Option<(f32, f32)>,
    focus_search: bool,
    pinned: bool,
    dirty: bool,
    pub notice: Option<String>,
}

impl Panel {
    pub fn new(appearance: Appearance, notice: Option<String>) -> Self {
        Self {
            appearance,
            notice,
            dirty: true,
            focus_search: true,
            ..Self::default()
        }
    }

    pub fn invalidate(&mut self) {
        self.dirty = true;
    }

    fn refresh(&mut self, store: &Store) {
        if !std::mem::take(&mut self.dirty) {
            return;
        }
        let selected = self.items.get(self.selection).map(|item| item.id);
        let category = CATEGORIES[self.category].0;
        let filter = (!category.is_empty()).then_some(category);
        match store.counts().and_then(|counts| {
            store
                .list(filter, &self.query, 300)
                .map(|items| (counts, items))
        }) {
            Ok((counts, items)) => {
                self.counts = counts.into_iter().collect();
                self.selection = selected
                    .and_then(|id| items.iter().position(|item| item.id == id))
                    .unwrap_or(self.selection.min(items.len().saturating_sub(1)));
                let available: HashSet<_> = items
                    .iter()
                    .filter(|item| item.blob.is_some())
                    .map(|item| item.id)
                    .collect();
                self.thumbnails
                    .retain(|id, value| value.is_some() && available.contains(id));
                self.items = items;
            }
            Err(error) => self.notice = Some(error.to_string()),
        }
    }

    fn category(&mut self, category: usize) {
        if self.category != category {
            self.category = category;
            self.selection = 0;
            self.items.clear();
            self.invalidate();
        }
    }

    pub fn render(&mut self, ui: &mut Ui<'_>, store: &Store) -> Option<Action> {
        if ui.window_focused() {
            self.focused_once = true;
        } else if self.focused_once && !self.pinned {
            return Some(Action::Close);
        }

        let glass = *self
            .glass
            .get_or_insert_with(|| self.appearance.glass && desktop::glass(ui));
        let opacity = if glass {
            self.appearance.glass_opacity as f32 / 100.0
        } else {
            1.0
        };
        let background = ui.theme().background.alpha(opacity);
        let pointer = ui.input().pointer;
        let pointer_moved = std::mem::replace(&mut self.pointer, pointer) != pointer;
        let mut action = None;
        let mut scroll_selection = false;
        if ui.take_key(Key::Escape) {
            return Some(Action::Close);
        }
        if ui.take_key(Key::Tab) {
            let step = if ui.input().shift {
                CATEGORIES.len() - 1
            } else {
                1
            };
            self.category((self.category + step) % CATEGORIES.len());
            scroll_selection = true;
        }
        self.refresh(store);

        if ui.take_key(Key::Up) {
            self.selection = self.selection.saturating_sub(1);
            scroll_selection = true;
        }
        if ui.take_key(Key::Down) {
            self.selection = (self.selection + 1).min(self.items.len().saturating_sub(1));
            scroll_selection = true;
        }

        let pin = ui.shortcut_pressed(Shortcut::command('p'));
        let delete = ui
            .input()
            .shortcuts
            .contains(&Shortcut::command(Key::Backspace));
        if delete {
            ui.take_key(Key::Backspace);
        }
        if let Some(item) = self.items.get(self.selection) {
            if ui.key_pressed(Key::Enter) {
                action = Some(Action::Paste(item.id));
            } else if pin {
                action = Some(Action::Flag(item.id, "pinned", !item.pinned));
            } else if delete {
                action = Some(Action::Delete(item.id));
            }
        }
        for (item, digit) in self.items.iter().zip('1'..='9') {
            if ui.shortcut_pressed(Shortcut::command(digit)) {
                action = Some(Action::Paste(item.id));
            }
        }

        ui.column()
            .fill()
            .p(12)
            .gap(8)
            .bg(background)
            .children(|ui| {
                ui.row().w_fill().items_center().gap(8).children(|ui| {
                    let search = ui
                        .text_input(&mut self.query)
                        .w_fill()
                        .placeholder("Search clipboard history")
                        .response();
                    if std::mem::take(&mut self.focus_search) {
                        ui.focus(&search);
                    }
                    if search.changed() {
                        self.selection = 0;
                        self.items.clear();
                        self.invalidate();
                        scroll_selection = true;
                        action = None;
                    }
                    if search.submitted()
                        && let Some(item) = self.items.get(self.selection)
                    {
                        action = Some(Action::Paste(item.id));
                    }
                    if ui
                        .button(if self.pinned {
                            "Unpin window"
                        } else {
                            "Pin window"
                        })
                        .when(self.pinned, |button| button.primary())
                        .clicked()
                    {
                        self.pinned = !self.pinned;
                    }
                });

                ui.row().w_fill().gap(5).children(|ui| {
                    for (index, (id, label)) in CATEGORIES.iter().enumerate() {
                        let count = if id.is_empty() {
                            self.counts.values().sum()
                        } else {
                            self.counts.get(*id).copied().unwrap_or(0)
                        };
                        if ui
                            .button(format_args!("{label} {count}"))
                            .small()
                            .when(index == self.category, |button| button.primary())
                            .clicked()
                        {
                            self.category(index);
                            scroll_selection = true;
                        }
                    }
                });

                self.refresh(store);
                if self.items.is_empty() {
                    ui.column().fill().center().children(|ui| {
                        ui.text(if self.query.is_empty() {
                            "Nothing here yet. Copy something to get started."
                        } else {
                            "No matching clipboard items."
                        })
                        .muted();
                    });
                } else {
                    let mut hovered = None;
                    let list = ui
                        .list(self.items.len())
                        .h_fill()
                        .row_height(65)
                        .row_key(|index| self.items[index].id)
                        .show(|ui, index| {
                            let item = &self.items[index];
                            let thumbnail = item.blob.as_ref().and_then(|path| {
                                self.thumbnails
                                    .entry(item.id)
                                    .or_insert_with(|| load_thumbnail(path))
                                    .as_ref()
                            });
                            let (clicked, row) =
                                render_row(ui, item, thumbnail, index, self.selection == index);
                            if clicked.is_some() {
                                action = clicked;
                            }
                            if row.hovered() && ui.input().pointer.is_some() {
                                hovered = Some(index);
                            }
                        });
                    if scroll_selection {
                        ui.scroll_to_row(&list, self.selection);
                    } else if let Some(index) = hovered
                        && pointer_moved
                    {
                        self.selection = index;
                    }
                }

                if let Some(notice) = &self.notice {
                    ui.text(notice).line_clamp(2).muted();
                }
                ui.separator();
                ui.row().w_fill().items_center().gap(8).children(|ui| {
                    let modifier = if cfg!(target_os = "macos") {
                        "⌘"
                    } else {
                        "Ctrl+"
                    };
                    ui.text(format_args!(
                        "↑↓ Select   Enter Paste   Tab Category   {modifier}P Pin   Esc Close"
                    ))
                    .muted();
                    ui.spacer();
                    if ui.button("Settings").small().clicked() {
                        action = Some(Action::Settings);
                    }
                });
            });
        action
    }
}

fn render_row(
    ui: &mut Ui<'_>,
    item: &Item,
    thumbnail: Option<&Bitmap>,
    index: usize,
    selected: bool,
) -> (Option<Action>, cpui::Response) {
    let mut action = None;
    let selected_color = ui.theme().accent.alpha(0.14);
    let hover_color = ui.theme().muted;
    let (_, row) = ui
        .row()
        .w_fill()
        .h_fill()
        .px(8)
        .gap(7)
        .items_center()
        .rounded(6)
        .when(selected, |row| row.bg(selected_color))
        .hover(|style| {
            if selected {
                style
            } else {
                style.bg(hover_color)
            }
        })
        .children_with_response(|ui| {
            ui.text(&item.category).muted().w(42).truncate();
            if let Some(thumbnail) = thumbnail {
                ui.image(thumbnail).alt(&item.preview).size(78, 48);
            }
            ui.column().w_fill().min_w(0).gap(3).children(|ui| {
                if thumbnail.is_none() {
                    ui.text(&item.preview)
                        .font(if item.category == "code" {
                            FontKind::Mono
                        } else {
                            FontKind::Ui
                        })
                        .w_fill()
                        .line_clamp(2);
                }
                ui.text(metadata(item)).muted().w_fill().truncate();
            });
            if item.kind != "file"
                && ui
                    .button("Sync")
                    .small()
                    .ghost()
                    .when(item.sync, |button| button.primary())
                    .aria_label(if item.sync {
                        "Stop syncing item"
                    } else {
                        "Sync item"
                    })
                    .clicked()
            {
                action = Some(Action::Flag(item.id, "sync", !item.sync));
            }
            if ui
                .button(if item.pinned { "Unpin" } else { "Pin" })
                .small()
                .ghost()
                .when(item.pinned, |button| button.primary())
                .clicked()
            {
                action = Some(Action::Flag(item.id, "pinned", !item.pinned));
            }
            if ui.button("Delete").small().ghost().clicked() {
                action = Some(Action::Delete(item.id));
            }
            if index < 9 {
                ui.text(if cfg!(target_os = "macos") {
                    format!("⌘{}", index + 1)
                } else {
                    format!("Ctrl+{}", index + 1)
                })
                .font(FontKind::Mono)
                .muted();
            }
        });
    (
        action.or_else(|| row.clicked().then_some(Action::Paste(item.id))),
        row,
    )
}

fn load_thumbnail(path: &str) -> Option<Bitmap> {
    let mut reader = image::ImageReader::open(path)
        .ok()?
        .with_guessed_format()
        .ok()?;
    let mut limits = image::Limits::default();
    limits.max_alloc = Some(128 * 1024 * 1024);
    reader.limits(limits);
    let rgba = reader.decode().ok()?.thumbnail(156, 96).into_rgba8();
    let (width, height) = rgba.dimensions();
    Bitmap::from_rgba(width, height, rgba.into_raw())
}

fn metadata(item: &Item) -> String {
    let source = item.source_app.as_deref().unwrap_or("Unknown source");
    let size = match (item.file_count, item.size_bytes) {
        (Some(1), _) => "1 file".to_owned(),
        (Some(count), _) => format!("{count} files"),
        (_, Some(bytes)) if bytes >= 1_048_576 => format!("{:.1} MB", bytes as f64 / 1_048_576.0),
        (_, Some(bytes)) if bytes >= 1024 => format!("{:.1} KB", bytes as f64 / 1024.0),
        (_, Some(bytes)) => format!("{bytes} B"),
        _ => "Unknown size".to_owned(),
    };
    let copied = chrono::DateTime::from_timestamp_millis(item.copied_at)
        .filter(|_| item.copied_at > 0)
        .map(|date| {
            date.with_timezone(&chrono::Local)
                .format("%Y-%m-%d %H:%M:%S")
                .to_string()
        })
        .unwrap_or_else(|| "Unknown copy time".into());
    format!("{source} · {size} · {copied}")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::store::NewItem;

    struct TestPanel {
        panel: Panel,
        store: Store,
        action: Option<Action>,
    }

    impl cpui::App for TestPanel {
        fn ui(&mut self, ui: &mut Ui<'_>) {
            if let Some(action) = self.panel.render(ui, &self.store) {
                self.action = Some(action);
            }
        }
    }

    #[test]
    fn searches_and_pastes_by_keyboard_from_the_panel() {
        let directory = tempfile::tempdir().unwrap();
        let store = Store::open(&directory.path().join("clipboard.db")).unwrap();
        for content in ["first", "éxample"] {
            store
                .upsert(NewItem {
                    kind: "text",
                    category: "text",
                    content: content.into(),
                    hash: content.into(),
                    blob: None,
                    copied_at: 123,
                    source_app: None,
                })
                .unwrap();
        }
        let mut app = TestPanel {
            panel: Panel::new(Appearance::default(), None),
            store,
            action: None,
        };
        let mut context = cpui::Context::new(cpui::Theme::light());
        let mut target = cpui::Offscreen::new(600.0, 560.0, 1.0).unwrap();
        assert!(context.frame(&mut target, &mut app).drawn);
        context.input.text.push_str("éx");
        context.frame(&mut target, &mut app);
        assert_eq!(app.panel.items.len(), 1);
        let selected = app.panel.items[0].id;
        context.input.push_key(Key::Tab);
        context.frame(&mut target, &mut app);
        assert_eq!(app.panel.category, 1);
        context.input.push_key(Key::Enter);
        context.frame(&mut target, &mut app);
        assert!(matches!(app.action, Some(Action::Paste(id)) if id == selected));
    }
}
