use std::collections::{HashMap, HashSet};

use cpui::{Bitmap, FontKind, IconName, Key, Scrollbar, Shortcut, Ui};

use crate::{
    classify::{is_command, is_hash_or_id, is_path, is_terminal_output},
    desktop,
    panel_preview::{self, Preview},
    settings::Appearance,
    store::{Item, Store},
};

const PANEL_RADIUS: f32 = 16.0;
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
    Preview(i64),
    Flag(i64, &'static str, bool),
    Delete(i64),
    UndoDelete(uuid::Uuid),
}

#[derive(Clone, Copy)]
enum Row {
    Section(&'static str),
    Terminal(i64, usize),
    Item(i64, usize),
}

#[derive(Default)]
pub struct Panel {
    appearance: Appearance,
    #[cfg(target_os = "macos")]
    glass: Option<bool>,
    #[cfg(windows)]
    glass: desktop::Glass,
    query: String,
    category: usize,
    items: Vec<Item>,
    counts: HashMap<String, i64>,
    rows: Vec<Row>,
    search_focused: bool,
    pub preview: Option<Preview>,
    thumbnails: HashMap<i64, Option<Bitmap>>,
    thumbnail_requests: Vec<(i64, String)>,
    selection: usize,
    focused_once: bool,
    pointer: Option<(f32, f32)>,
    focus_search: bool,
    pinned: bool,
    dirty: bool,
    pub notice: Option<String>,
    undo: Option<(uuid::Uuid, String)>,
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
                self.thumbnails.retain(|id, _| available.contains(id));
                self.rows = history_rows(&items, self.query.trim().is_empty());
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

    pub fn open_preview(&mut self, ui: &mut Ui<'_>, id: i64) -> Option<uuid::Uuid> {
        let item = self.items.iter().find(|item| item.id == id)?;
        let preview = Preview::new(item);
        let request = preview.request;
        self.preview = Some(preview);
        ui.open_dialog(panel_preview::DIALOG);
        Some(request)
    }

    pub fn take_thumbnail_requests(&mut self) -> Vec<(i64, String)> {
        std::mem::take(&mut self.thumbnail_requests)
    }

    pub fn thumbnail_loaded(&mut self, id: i64, path: &str, bitmap: Option<Bitmap>) {
        if self
            .items
            .iter()
            .any(|item| item.id == id && item.blob.as_deref() == Some(path))
        {
            self.thumbnails.insert(id, bitmap);
        }
    }

    pub fn show_undo(&mut self, id: uuid::Uuid, message: String) {
        self.undo = Some((id, message));
    }

    pub fn clear_undo(&mut self, id: uuid::Uuid) {
        if self
            .undo
            .as_ref()
            .is_some_and(|(current, _)| *current == id)
        {
            self.undo = None;
        }
    }

    pub fn render(
        &mut self,
        ui: &mut Ui<'_>,
        store: &Store,
        update_available: bool,
    ) -> Option<Action> {
        if ui.window_focused() {
            self.focused_once = true;
        } else if self.focused_once && !self.pinned {
            return Some(Action::Close);
        }

        #[cfg(windows)]
        let glass = self.appearance.glass && self.glass.show(ui, PANEL_RADIUS);
        #[cfg(target_os = "macos")]
        let glass = *self
            .glass
            .get_or_insert_with(|| self.appearance.glass && desktop::glass(ui));
        let opacity = if glass {
            self.appearance.glass_opacity as f32 / 100.0
        } else {
            1.0
        };
        let background = ui.theme().background.alpha(opacity);
        let border = ui.theme().border;
        let pointer = ui.input().pointer;
        let pointer_moved = std::mem::replace(&mut self.pointer, pointer) != pointer;
        let mut action = None;
        let mut scroll_selection = false;
        let modal = ui.is_dialog_open(panel_preview::DIALOG);
        if !modal && ui.shortcut_pressed(Shortcut::command('f')) {
            self.focus_search = true;
        }
        if !modal && ui.take_key(Key::Escape) {
            return Some(Action::Close);
        }
        if !modal && ui.take_key(Key::Tab) {
            let step = if ui.input().shift {
                CATEGORIES.len() - 1
            } else {
                1
            };
            self.category((self.category + step) % CATEGORIES.len());
            scroll_selection = true;
        }
        self.refresh(store);

        if !modal && ui.take_key(Key::Up) {
            self.selection = self.selection.saturating_sub(1);
            self.search_focused = false;
            ui.clear_focus();
            scroll_selection = true;
        }
        if !modal && ui.take_key(Key::Down) {
            self.selection = (self.selection + 1).min(self.items.len().saturating_sub(1));
            self.search_focused = false;
            ui.clear_focus();
            scroll_selection = true;
        }

        if !modal {
            let pin = ui.shortcut_pressed(Shortcut::command('p'));
            let delete = (!self.search_focused && ui.take_key(Key::Delete))
                || ((!self.search_focused || self.query.is_empty())
                    && ui
                        .input()
                        .shortcuts
                        .contains(&Shortcut::command(Key::Backspace)));
            if delete {
                ui.take_key(Key::Backspace);
            }
            let preview = ui.take_key(Key::F2)
                || (!self.search_focused && (ui.take_key(Key::Right) || ui.take_key(Key::Space)));
            if let Some(item) = self.items.get(self.selection) {
                if preview {
                    action = Some(Action::Preview(item.id));
                } else if ui.key_pressed(Key::Enter) {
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
        }

        ui.column()
            .fill()
            .p(12)
            .gap(8)
            .rounded(PANEL_RADIUS)
            .border(1, border)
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
                    self.search_focused = search.focused();
                    if search.changed() {
                        self.selection = 0;
                        self.items.clear();
                        self.invalidate();
                        scroll_selection = true;
                        action = None;
                    }
                    if !modal
                        && search.submitted()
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
                        if count == 0 && index != 0 && index != self.category {
                            continue;
                        }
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
                        .list(self.rows.len())
                        .h_fill()
                        .estimated_row_height(49)
                        .scrollbar(Scrollbar::Auto)
                        .scrollbar_gutter()
                        .row_key(|index| match self.rows[index] {
                            Row::Section(label) => (0, label, 0),
                            Row::Terminal(id, _) => (1, "", id),
                            Row::Item(id, _) => (2, "", id),
                        })
                        .show(|ui, row| match self.rows[row] {
                            Row::Section(label) => {
                                ui.row().h(26).px(8).items_center().children(|ui| {
                                    ui.text(label).text_size(11).font_bold().muted();
                                });
                            }
                            Row::Terminal(_, count) => {
                                ui.row().h(23).px(8).items_center().children(|ui| {
                                    ui.text(format_args!("Terminal output · {count} clips"))
                                        .text_size(10)
                                        .muted();
                                });
                            }
                            Row::Item(_, index) => {
                                let item = &self.items[index];
                                let thumbnail = item.blob.as_ref().and_then(|path| {
                                    self.thumbnails
                                        .entry(item.id)
                                        .or_insert_with(|| {
                                            self.thumbnail_requests.push((item.id, path.clone()));
                                            None
                                        })
                                        .as_ref()
                                });
                                let (clicked, row) = render_row(
                                    ui,
                                    item,
                                    thumbnail,
                                    index,
                                    self.selection == index,
                                    &self.query,
                                );
                                if clicked.is_some() {
                                    action = clicked;
                                }
                                if row.hovered() && ui.input().pointer.is_some() {
                                    hovered = Some(index);
                                }
                            }
                        });
                    if scroll_selection {
                        if let Some(row) = self.rows.iter().position(
                            |row| matches!(row, Row::Item(_, index) if *index == self.selection),
                        ) {
                            ui.scroll_to_row(&list, row);
                        }
                    } else if let Some(index) = hovered
                        && pointer_moved
                    {
                        self.selection = index;
                        self.search_focused = false;
                        ui.clear_focus();
                    }
                }

                if let Some(notice) = &self.notice {
                    ui.text(notice).line_clamp(2).muted();
                }
                if let Some((undo_id, message)) = &self.undo {
                    let undo_id = *undo_id;
                    let message = message.clone();
                    ui.row()
                        .w_fill()
                        .items_center()
                        .justify_between()
                        .gap(8)
                        .children(|ui| {
                            ui.text(message).text_size(11).muted();
                            if ui.button("Undo").small().primary().clicked() {
                                action = Some(Action::UndoDelete(undo_id));
                                self.undo = None;
                            }
                        });
                }
                ui.separator();
                ui.row().w_fill().items_center().gap(8).children(|ui| {
                    let pin_key = if cfg!(target_os = "macos") {
                        "⌘P"
                    } else {
                        "Ctrl+P"
                    };
                    let number_keys = if cfg!(target_os = "macos") {
                        "⌘1–9"
                    } else {
                        "Ctrl+1–9"
                    };
                    for (key, label) in [
                        ("↑↓", "Select"),
                        ("Enter", "Paste"),
                        ("F2", "Preview"),
                        (pin_key, "Pin"),
                        (number_keys, "Paste"),
                        ("Esc", "Close"),
                    ] {
                        ui.row().items_center().gap(3).children(|ui| {
                            ui.kbd(key);
                            ui.text(label).text_size(10).muted();
                        });
                    }
                    ui.spacer();
                    if ui
                        .button(if update_available {
                            "Update available"
                        } else {
                            "Settings"
                        })
                        .small()
                        .clicked()
                    {
                        action = Some(Action::Settings);
                    }
                });
            });
        if let Some(preview) = &mut self.preview
            && let Some(id) = preview.render(ui)
        {
            action = Some(Action::Paste(id));
        }
        action
    }
}

fn render_row(
    ui: &mut Ui<'_>,
    item: &Item,
    thumbnail: Option<&Bitmap>,
    index: usize,
    selected: bool,
    query: &str,
) -> (Option<Action>, cpui::Response) {
    let mut action = None;
    let accent = ui.theme().accent;
    let surface = ui.theme().surface;
    let hover = ui.theme().muted;
    let border = ui.theme().border;
    let shortcut_color = ui.theme().muted_foreground;
    let exact = exact_time(item.activity_at);
    let (_, row) = ui
        .row()
        .w_fill()
        .h(49)
        .px(7)
        .gap(7)
        .items_center()
        .rounded(6)
        .bg(if selected {
            accent.alpha(0.14)
        } else {
            surface
        })
        .border(1, if selected { accent.alpha(0.7) } else { border })
        .hover(|style| if selected { style } else { style.bg(hover) })
        .children_with_response(|ui| {
            ui.row()
                .size(36, 34)
                .center()
                .bg_muted()
                .rounded(5)
                .children(|ui| {
                    if let Some(thumbnail) = thumbnail {
                        ui.image(thumbnail).alt(&item.preview).size(36, 34);
                    } else {
                        let icon = content_icon(item, &item.preview);
                        ui.icon(icon).size(17);
                    }
                });
            ui.column().w_fill().min_w(0).gap(2).children(|ui| {
                let summary = item
                    .preview
                    .split_whitespace()
                    .collect::<Vec<_>>()
                    .join(" ");
                let summary = if summary.is_empty() {
                    "Whitespace"
                } else {
                    &summary
                };
                let summary_response =
                    highlighted_summary(ui, summary, query, item.category == "code");
                ui.tooltip(&summary_response, summary);
                metadata_line(ui, item);
            });

            if selected {
                if icon_button(ui, "Preview item", IconName::Eye, false) {
                    action = Some(Action::Preview(item.id));
                }
                if item.kind != "file"
                    && icon_button(
                        ui,
                        if item.sync {
                            "Stop syncing item"
                        } else {
                            "Sync item"
                        },
                        IconName::Cloud,
                        item.sync,
                    )
                {
                    action = Some(Action::Flag(item.id, "sync", !item.sync));
                }
                if icon_button(
                    ui,
                    if item.pinned {
                        "Unpin item"
                    } else {
                        "Pin item"
                    },
                    IconName::Pin,
                    item.pinned,
                ) {
                    action = Some(Action::Flag(item.id, "pinned", !item.pinned));
                }
                if icon_button(ui, "Delete item", IconName::Trash, false) {
                    action = Some(Action::Delete(item.id));
                }
            } else {
                if item.sync {
                    ui.icon(IconName::Cloud).size(14);
                }
                if item.pinned {
                    ui.icon(IconName::Pin).size(14);
                }
            }
            if index < 9 {
                let modifier = if cfg!(target_os = "macos") {
                    "⌘"
                } else {
                    "Ctrl+"
                };
                ui.text(format_args!("{modifier}{}", index + 1))
                    .font(FontKind::Mono)
                    .text_size(10)
                    .text_color(shortcut_color);
            }
        });
    if let Some(exact) = exact {
        let copied = exact_time(item.copied_at).unwrap_or_else(|| "at an unknown time".into());
        ui.tooltip(
            &row,
            format_args!("Last activity {exact} · copied {copied}"),
        );
    }
    (
        action.or_else(|| row.clicked().then_some(Action::Paste(item.id))),
        row,
    )
}

fn highlighted_summary(ui: &mut Ui<'_>, summary: &str, query: &str, code: bool) -> cpui::Response {
    let query = query.trim();
    let needle = query.to_ascii_lowercase();
    let found = (!needle.is_empty())
        .then(|| summary.to_ascii_lowercase().find(&needle))
        .flatten();
    let highlight = ui.theme().accent.alpha(0.27);
    ui.rich_text::<()>(|runs| {
        if code {
            if let Some(start) = found {
                let end = start + query.len();
                if summary.is_char_boundary(start) && summary.is_char_boundary(end) {
                    runs.text(&summary[..start]).mono();
                    runs.text(&summary[start..end])
                        .mono()
                        .bg(highlight)
                        .font_bold();
                    runs.text(&summary[end..]).mono();
                } else {
                    runs.text(summary).mono();
                }
            } else {
                runs.text(summary).mono();
            }
        } else if let Some(start) = found {
            let end = start + query.len();
            if summary.is_char_boundary(start) && summary.is_char_boundary(end) {
                runs.text(&summary[..start]);
                runs.text(&summary[start..end]).bg(highlight).font_bold();
                runs.text(&summary[end..]);
            } else {
                runs.text(summary);
            }
        } else {
            runs.text(summary);
        }
    })
    .w_fill()
    .truncate()
    .text_size(13)
    .response()
}

fn metadata_line(ui: &mut Ui<'_>, item: &Item) {
    let time = relative_time(item.activity_at);
    let source = item.source_app.as_deref().filter(|value| {
        !value.trim().is_empty() && !value.trim().eq_ignore_ascii_case("unknown source")
    });
    let size = useful_size(item);
    let color = ui.theme().muted_foreground;
    ui.rich_text::<()>(|runs| {
        runs.bold(time).text_color(color);
        if let Some(source) = source {
            runs.text(" · ");
            runs.text(source).muted();
        }
        if let Some(size) = size {
            runs.text(" · ").muted();
            runs.text(size).muted();
        }
    })
    .w_fill()
    .truncate()
    .text_size(10);
}

fn useful_size(item: &Item) -> Option<String> {
    if let Some(count) = item.file_count {
        return Some(if count == 1 {
            "1 file".into()
        } else {
            format!("{count} files")
        });
    }
    let bytes = item.size_bytes?;
    if bytes < 1024 {
        return None;
    }
    Some(if bytes >= 1_048_576 {
        format!("{:.1} MB", bytes as f64 / 1_048_576.0)
    } else {
        format!("{:.1} KB", bytes as f64 / 1024.0)
    })
}

fn content_icon(item: &Item, summary: &str) -> IconName {
    match item.category.as_str() {
        "code" if is_terminal_output(summary) || is_command(summary) => IconName::Terminal,
        "code" => IconName::FileCode,
        "link" => IconName::Link,
        "image" => IconName::Image,
        "file" => IconName::Files,
        _ if is_hash_or_id(summary) => IconName::Hash,
        _ if is_path(summary) => IconName::Folder,
        _ if is_command(summary) => IconName::Terminal,
        _ if item.size_bytes.is_some_and(|bytes| bytes >= 512) => IconName::AlignJustify,
        _ => IconName::Text,
    }
}

fn icon_button(ui: &mut Ui<'_>, label: &str, icon: IconName, active: bool) -> bool {
    ui.button(label)
        .icon(icon)
        .icon_only()
        .small()
        .ghost()
        .when(active, |button| button.primary())
        .tooltip(label)
        .clicked()
}

fn history_rows(items: &[Item], group_terminal: bool) -> Vec<Row> {
    let today = chrono::Local::now().date_naive();
    let mut section = None;
    let mut rows = Vec::with_capacity(items.len() + 4);
    let section_for = |item: &Item| {
        if item.pinned {
            return "Pinned";
        }
        let day = chrono::DateTime::from_timestamp_millis(item.activity_at)
            .map(|date| date.with_timezone(&chrono::Local).date_naive());
        let Some(day) = day else { return "Older" };
        match (today - day).num_days() {
            age if age <= 0 => "Today",
            1 => "Yesterday",
            2..=6 => "This week",
            7..=30 => "This month",
            _ => "Older",
        }
    };
    let mut index = 0;
    while let Some(item) = items.get(index) {
        let label = section_for(item);
        if section != Some(label) {
            rows.push(Row::Section(label));
            section = Some(label);
        }
        let mut end = index + 1;
        if group_terminal
            && item.category == "code"
            && item.source_app.is_some()
            && is_terminal_output(&item.preview)
        {
            while let Some(next) = items.get(end) {
                let gap = items[end - 1].activity_at.saturating_sub(next.activity_at);
                if section_for(next) != label
                    || next.source_app != item.source_app
                    || next.category != "code"
                    || !(0..=5_000).contains(&gap)
                    || !is_terminal_output(&next.preview)
                {
                    break;
                }
                end += 1;
            }
        }
        if end - index > 1 {
            rows.push(Row::Terminal(item.id, end - index));
        }
        for (offset, item) in items[index..end].iter().enumerate() {
            rows.push(Row::Item(item.id, index + offset));
        }
        index = end;
    }
    rows
}

pub fn exact_time(timestamp: i64) -> Option<String> {
    chrono::DateTime::from_timestamp_millis(timestamp)
        .filter(|_| timestamp > 0)
        .map(|date| {
            date.with_timezone(&chrono::Local)
                .format("%Y-%m-%d %H:%M:%S")
                .to_string()
        })
}

fn relative_time(timestamp: i64) -> String {
    if timestamp <= 0 {
        return "Unknown copy time".into();
    }
    let minutes = crate::store::now_ms().saturating_sub(timestamp) / 60_000;
    if minutes < 1 {
        return "Just now".into();
    }
    if minutes < 60 {
        return format!(
            "{minutes} minute{} ago",
            if minutes == 1 { "" } else { "s" }
        );
    }
    let today = chrono::Local::now().date_naive();
    if let Some(day) = chrono::DateTime::from_timestamp_millis(timestamp)
        .map(|date| date.with_timezone(&chrono::Local).date_naive())
    {
        let age = (today - day).num_days();
        if age == 1 {
            let time = chrono::DateTime::from_timestamp_millis(timestamp)
                .map(|date| {
                    date.with_timezone(&chrono::Local)
                        .format("%H:%M")
                        .to_string()
                })
                .unwrap_or_default();
            return format!("Yesterday {time}");
        }
    }
    let (count, unit) = match minutes {
        525_600.. => (minutes / 525_600, "year"),
        43_200.. => (minutes / 43_200, "month"),
        1_440.. => (minutes / 1_440, "day"),
        60.. => (minutes / 60, "hour"),
        _ => (minutes, "minute"),
    };
    format!("{count} {unit}{} ago", if count == 1 { "" } else { "s" })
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
            if let Some(action) = self.panel.render(ui, &self.store, false) {
                if let Action::Preview(id) = action
                    && let Some(request) = self.panel.open_preview(ui, id)
                {
                    self.panel
                        .preview
                        .as_mut()
                        .unwrap()
                        .complete(request, panel_preview::load(&self.store, id));
                }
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
        context.input.push_key(Key::F2);
        context.frame(&mut target, &mut app);
        assert!(matches!(app.action.take(), Some(Action::Preview(id)) if id == selected));
        context.input.push_key(Key::Escape);
        context.frame(&mut target, &mut app);
        assert!(
            app.action.is_none(),
            "Escape closes the preview before closing the panel"
        );
        context.input.push_key(Key::Enter);
        context.frame(&mut target, &mut app);
        assert!(matches!(app.action, Some(Action::Paste(id)) if id == selected));
    }
}
