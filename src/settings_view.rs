use cpui::{Key, KeyCode, Shortcut, Ui};

use crate::{
    settings::{MAX_ITEMS, MIN_ITEMS, SENSITIVE_EXPIRY_OPTIONS, SYNC_CATEGORIES, Settings},
    syncer,
    updates::{self, Updates},
};

pub enum Action {
    Save,
    Test,
    RemoveSecret,
    Sync,
    Clear(bool),
    Update(updates::Action),
}

pub struct SettingsView {
    pub form: Settings,
    pub secret: String,
    pub has_secret: bool,
    pub credential_busy: bool,
    pub testing: bool,
    pub syncing: bool,
    pub recording: bool,
    pub notice: Option<String>,
    confirm_clear: bool,
}

impl SettingsView {
    pub fn new(form: Settings) -> Self {
        Self {
            form,
            secret: String::new(),
            has_secret: false,
            credential_busy: false,
            testing: false,
            syncing: false,
            recording: false,
            notice: None,
            confirm_clear: false,
        }
    }

    pub fn render(
        &mut self,
        ui: &mut Ui<'_>,
        status: &syncer::Status,
        updates: &Updates,
        saved: &Settings,
    ) -> Option<Action> {
        if self.recording {
            if ui.take_key(Key::Escape) {
                self.recording = false;
            } else if let Some(shortcut) = ui.input().shortcuts.first().copied() {
                if let Some(accelerator) = accelerator(shortcut)
                    && accelerator.parse::<global_hotkey::hotkey::HotKey>().is_ok()
                {
                    self.form.hotkey = accelerator;
                    self.notice = None;
                    self.recording = false;
                } else {
                    self.notice = Some("Choose a supported key with at least one modifier.".into());
                }
            }
        }

        let mut action = None;
        ui.column()
            .fill()
            .p(18)
            .gap(12)
            .disabled(updates.installing)
            .children(|ui| {
                ui.heading("Settings");
                ui.scroll().w_fill().h_fill().gap(14).pr(8).children(|ui| {
                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("General");
                        ui.row()
                            .w_fill()
                            .items_center()
                            .justify_between()
                            .children(|ui| {
                                ui.text("Open clipboard panel");
                                let label = if self.recording {
                                    "Press shortcut…"
                                } else {
                                    &self.form.hotkey
                                };
                                if ui.button(label).clicked() {
                                    self.recording = !self.recording;
                                }
                            });
                        ui.row()
                            .w_fill()
                            .items_center()
                            .justify_between()
                            .children(|ui| {
                                ui.text("History size");
                                ui.number_input(&mut self.form.max_items, MIN_ITEMS..=MAX_ITEMS)
                                    .w(130)
                                    .aria_label("History size");
                            });
                        ui.row()
                            .w_fill()
                            .items_center()
                            .justify_between()
                            .children(|ui| {
                                ui.text("Sensitive clip expiry");
                                ui.select(
                                    &mut self.form.sensitive_expiry_secs,
                                    &SENSITIVE_EXPIRY_OPTIONS,
                                )
                                .w(150);
                            });
                        ui.text("Detected passwords, keys, and tokens are excluded from sync.")
                            .muted();
                    });

                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("Appearance");
                        ui.checkbox(&mut self.form.appearance.compact, "Compact history");
                        ui.checkbox(&mut self.form.appearance.glass, "Glass effect");
                        ui.row().w_fill().items_center().gap(10).children(|ui| {
                            ui.text(format_args!(
                                "Glass opacity {}%",
                                self.form.appearance.glass_opacity
                            ));
                            ui.slider(&mut self.form.appearance.glass_opacity, 30..=95)
                                .step(1)
                                .aria_label("Glass opacity")
                                .disabled(!self.form.appearance.glass);
                        });
                        field(
                            ui,
                            "Interface font",
                            &mut self.form.appearance.font_ui,
                            "System default",
                        );
                        field(
                            ui,
                            "Code font",
                            &mut self.form.appearance.font_mono,
                            "System monospace",
                        );
                    });

                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("S3 storage");
                        field(
                            ui,
                            "Endpoint",
                            &mut self.form.s3.endpoint,
                            "Blank for AWS S3",
                        );
                        field(ui, "Region", &mut self.form.s3.region, "us-east-1");
                        field(ui, "Bucket", &mut self.form.s3.bucket, "");
                        field(ui, "Path prefix", &mut self.form.s3.prefix, "cv-programer/");
                        field(ui, "Access key ID", &mut self.form.s3.access_key, "");
                        ui.text("Secret access key");
                        ui.text_input(&mut self.secret)
                            .w_fill()
                            .password()
                            .aria_label("Secret access key")
                            .placeholder(if self.has_secret {
                                "Stored in system credentials"
                            } else {
                                "Enter secret key"
                            });
                        ui.checkbox(&mut self.form.s3.path_style, "Path-style URLs");
                        ui.row().gap(8).children(|ui| {
                            if ui
                                .button(if self.testing {
                                    "Testing…"
                                } else {
                                    "Test connection"
                                })
                                .disabled(self.testing || self.credential_busy)
                                .clicked()
                            {
                                action = Some(Action::Test);
                            }
                            if self.has_secret
                                && ui
                                    .button("Remove saved secret")
                                    .disabled(self.credential_busy)
                                    .clicked()
                            {
                                action = Some(Action::RemoveSecret);
                            }
                        });
                    });

                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("Sync");
                        ui.checkbox(&mut self.form.sync.enabled, "Enable sync");
                        ui.text("Sync automatically");
                        ui.row().gap(6).children(|ui| {
                            for (id, label) in SYNC_CATEGORIES
                                .into_iter()
                                .zip(["Text", "Code", "Links", "Images"])
                            {
                                let selected =
                                    self.form.sync.categories.iter().any(|value| value == id);
                                if ui
                                    .button(label)
                                    .small()
                                    .when(selected, |button| button.primary())
                                    .clicked()
                                {
                                    if selected {
                                        self.form.sync.categories.retain(|value| value != id);
                                    } else {
                                        self.form.sync.categories.push(id.into());
                                    }
                                }
                            }
                        });
                        ui.text("File lists stay on this device.").muted();
                        ui.row()
                            .w_fill()
                            .items_center()
                            .justify_between()
                            .children(|ui| {
                                ui.text("Check every (seconds)");
                                ui.number_input(&mut self.form.sync.interval_secs, 60..=3600)
                                    .step(60)
                                    .w(130)
                                    .aria_label("Sync interval in seconds");
                            });
                        ui.row()
                            .w_fill()
                            .items_center()
                            .justify_between()
                            .children(|ui| {
                                ui.text("Skip images larger than (MB)");
                                ui.number_input(&mut self.form.sync.max_blob_mb, 1..=100)
                                    .w(130)
                                    .aria_label("Maximum image size in MB");
                            });
                        ui.text(sync_status(status)).muted();
                        if ui
                            .button(if self.syncing {
                                "Syncing…"
                            } else {
                                "Sync now"
                            })
                            .disabled(
                                self.syncing || !self.form.sync.enabled || self.credential_busy,
                            )
                            .clicked()
                        {
                            action = Some(Action::Sync);
                        }
                    });

                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("Software updates");
                        ui.text(concat!("Installed version ", env!("CARGO_PKG_VERSION")))
                            .muted();
                        if updates.configured() {
                            let mut automatic = !self.form.disable_auto_update_check;
                            ui.checkbox(&mut automatic, "Check automatically");
                            self.form.disable_auto_update_check = !automatic;
                        }
                        if !updates.message.is_empty() {
                            ui.text(&updates.message).w_fill().muted();
                        }
                        let unsaved =
                            &self.form != saved || !self.secret.is_empty() || self.credential_busy;
                        ui.row().gap(6).children(|ui| {
                            if ui
                                .button("Check for updates")
                                .small()
                                .disabled(!updates.configured() || updates.busy)
                                .clicked()
                            {
                                action = Some(Action::Update(updates::Action::Check));
                            }
                            if updates.ready() {
                                if ui
                                    .button("Restart to install")
                                    .small()
                                    .disabled(updates.busy || unsaved)
                                    .clicked()
                                {
                                    action = Some(Action::Update(updates::Action::Install));
                                }
                            } else if updates.available()
                                && ui
                                    .button("Download update")
                                    .small()
                                    .disabled(updates.busy)
                                    .clicked()
                            {
                                action = Some(Action::Update(updates::Action::Download));
                            }
                            if ui.button("View releases").small().clicked() {
                                action = Some(Action::Update(updates::Action::Releases));
                            }
                        });
                        if updates.ready() && unsaved {
                            ui.text("Save your settings before restarting.").muted();
                        }
                    });

                    ui.card().w_fill().gap(8).children(|ui| {
                        ui.heading("Data");
                        ui.text("Clear history on this device");
                        if self.confirm_clear {
                            ui.row().gap(8).children(|ui| {
                                if ui.button("Keep pinned").clicked() {
                                    action = Some(Action::Clear(true));
                                    self.confirm_clear = false;
                                }
                                if ui.button("Delete all").danger().clicked() {
                                    action = Some(Action::Clear(false));
                                    self.confirm_clear = false;
                                }
                                if ui.button("Cancel").clicked() {
                                    self.confirm_clear = false;
                                }
                            });
                        } else if ui.button("Clear…").clicked() {
                            self.confirm_clear = true;
                        }
                    });
                });
                ui.separator();
                ui.row()
                    .w_fill()
                    .items_center()
                    .justify_between()
                    .gap(8)
                    .children(|ui| {
                        ui.text(self.notice.as_deref().unwrap_or(""))
                            .w_fill()
                            .line_clamp(3);
                        if ui
                            .button("Save")
                            .primary()
                            .disabled(self.credential_busy || self.recording)
                            .clicked()
                        {
                            action = Some(Action::Save);
                        }
                    });
            });
        action
    }
}

fn field(ui: &mut Ui<'_>, label: &str, value: &mut String, placeholder: &str) {
    ui.text(label);
    ui.text_input(value)
        .w_fill()
        .aria_label(label)
        .placeholder(placeholder);
}

fn sync_status(status: &syncer::Status) -> String {
    if let Some(error) = &status.error {
        return format!("Last sync failed: {error}");
    }
    if status.at == 0 {
        return "No sync recorded yet".into();
    }
    let time = chrono::DateTime::from_timestamp_millis(status.at)
        .map(|date| {
            date.with_timezone(&chrono::Local)
                .format("%Y-%m-%d %H:%M:%S")
                .to_string()
        })
        .unwrap_or_default();
    let report = &status.report;
    format!(
        "{time} · {} uploaded · {} downloaded · {} deleted · {} skipped",
        report.uploaded, report.downloaded, report.deleted, report.skipped
    )
}

fn accelerator(shortcut: Shortcut) -> Option<String> {
    let mods = shortcut.mods;
    let mut parts = Vec::new();
    if mods.cmd || windows_key_down() {
        parts.push("Super".into());
    }
    if mods.ctrl {
        parts.push("Control".into());
    }
    if mods.alt {
        parts.push("Alt".into());
    }
    if mods.shift {
        parts.push("Shift".into());
    }
    if parts.is_empty() {
        return None;
    }
    let name = match shortcut.key {
        KeyCode::Char(key) => match key {
            '`' => "Backquote".into(),
            '-' => "Minus".into(),
            '=' => "Equal".into(),
            '[' => "BracketLeft".into(),
            ']' => "BracketRight".into(),
            ';' => "Semicolon".into(),
            '\'' => "Quote".into(),
            ',' => "Comma".into(),
            '.' => "Period".into(),
            '/' => "Slash".into(),
            '\\' => "Backslash".into(),
            key => key.to_ascii_uppercase().to_string(),
        },
        KeyCode::Named(key) => format!("{key:?}"),
    };
    parts.push(name);
    Some(parts.join("+"))
}

#[cfg(target_os = "windows")]
fn windows_key_down() -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{GetKeyState, VK_LWIN, VK_RWIN};
    unsafe { GetKeyState(i32::from(VK_LWIN)) < 0 || GetKeyState(i32::from(VK_RWIN)) < 0 }
}

#[cfg(not(target_os = "windows"))]
fn windows_key_down() -> bool {
    false
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn settings_can_render_at_the_minimum_window_size() {
        struct TestSettings(SettingsView);
        impl cpui::App for TestSettings {
            fn ui(&mut self, ui: &mut Ui<'_>) {
                assert!(
                    self.0
                        .render(
                            ui,
                            &syncer::Status::default(),
                            &Updates::new(),
                            &Settings::default()
                        )
                        .is_none()
                );
            }
        }
        let mut app = TestSettings(SettingsView::new(Settings::default()));
        let mut context = cpui::Context::new(cpui::Theme::light());
        let mut target = cpui::Offscreen::new(520.0, 480.0, 1.0).unwrap();
        assert!(context.frame(&mut target, &mut app).drawn);
        assert_eq!(target.snapshot().pixels.len(), 520 * 480);
    }
}
