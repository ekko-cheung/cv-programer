use serde::{Deserialize, Deserializer, Serialize};
use std::collections::BTreeMap;

pub const MIN_ITEMS: i64 = 50;
pub const MAX_ITEMS: i64 = 20_000;
pub const DEFAULT_SENSITIVE_EXPIRY_SECS: u64 = 15 * 60;
pub const SENSITIVE_EXPIRY_OPTIONS: [(u64, &str); 6] = [
    (0, "Off"),
    (60, "1 minute"),
    (5 * 60, "5 minutes"),
    (15 * 60, "15 minutes"),
    (60 * 60, "1 hour"),
    (24 * 60 * 60, "1 day"),
];

#[derive(Serialize, Deserialize, Clone, Default, PartialEq)]
#[serde(default)]
pub struct S3Config {
    /// Empty means AWS S3 for `region`; otherwise an S3-compatible endpoint (R2, MinIO, OSS…).
    pub endpoint: String,
    pub region: String,
    pub bucket: String,
    pub prefix: String,
    pub access_key: String,
    /// Use `endpoint/bucket/key` URLs instead of `bucket.endpoint` (needed by MinIO and some others).
    pub path_style: bool,
}

pub const SYNC_CATEGORIES: [&str; 4] = ["text", "code", "link", "image"];

#[derive(Serialize, Deserialize, Clone, PartialEq)]
#[serde(default)]
pub struct SyncConfig {
    pub enabled: bool,
    /// Items in these categories are synced automatically; others only when flagged with ☁.
    #[serde(deserialize_with = "deserialize_categories")]
    pub categories: Vec<String>,
    /// How often to poll the bucket for remote changes.
    pub interval_secs: u64,
    /// Larger images are skipped.
    pub max_blob_mb: u64,
}

fn deserialize_categories<'de, D: Deserializer<'de>>(
    deserializer: D,
) -> Result<Vec<String>, D::Error> {
    // An empty slice was sometimes written as null by the Go version.
    Ok(Option::<Vec<String>>::deserialize(deserializer)?.unwrap_or_default())
}

impl Default for SyncConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            categories: Vec::new(),
            interval_secs: 300,
            max_blob_mb: 10,
        }
    }
}

#[derive(Serialize, Deserialize, Clone, PartialEq)]
#[serde(default)]
pub struct Appearance {
    /// Translucent, blurred panel background (needs a transparent window, applied when the panel opens).
    pub glass: bool,
    pub compact: bool,
    /// Surface opacity over the blur, 30–95 (%).
    pub glass_opacity: u32,
    /// CSS font-family list tried before the system UI font; empty keeps the default.
    pub font_ui: String,
    /// Same, for code and shortcut labels.
    pub font_mono: String,
}

impl Default for Appearance {
    fn default() -> Self {
        Self {
            glass: false,
            compact: false,
            glass_opacity: 70,
            font_ui: String::new(),
            font_mono: String::new(),
        }
    }
}

/// Keeps only characters that can appear in a font-family list, so the value can't break out of a CSS declaration.
fn clean_font(s: &str) -> String {
    s.chars()
        .filter(|c| c.is_alphanumeric() || " ,'\"-_.".contains(*c))
        .take(200)
        .collect::<String>()
        .trim()
        .to_string()
}

#[derive(Serialize, Deserialize, Clone, PartialEq)]
#[serde(default)]
pub struct Settings {
    /// Global shortcut accelerator, e.g. "Super+Shift+V".
    pub hotkey: String,
    /// Unpinned items kept in history.
    pub max_items: i64,
    pub s3: S3Config,
    pub sync: SyncConfig,
    pub appearance: Appearance,
    pub disable_auto_update_check: bool,
    /// How long detected passwords, keys, and tokens stay in local history; 0 disables expiry.
    pub sensitive_expiry_secs: u64,
    #[serde(flatten)]
    extra: BTreeMap<String, serde_json::Value>,
}

pub fn default_hotkey() -> String {
    if cfg!(target_os = "macos") {
        "Super+Shift+V"
    } else {
        "Control+Shift+V"
    }
    .into()
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            hotkey: default_hotkey(),
            max_items: 2000,
            s3: S3Config::default(),
            sync: SyncConfig::default(),
            appearance: Appearance::default(),
            disable_auto_update_check: false,
            sensitive_expiry_secs: DEFAULT_SENSITIVE_EXPIRY_SECS,
            extra: BTreeMap::new(),
        }
    }
}

impl Settings {
    pub fn sanitized(mut self) -> Self {
        self.max_items = self.max_items.clamp(MIN_ITEMS, MAX_ITEMS);
        self.appearance.glass_opacity = self.appearance.glass_opacity.clamp(30, 95);
        self.appearance.font_ui = clean_font(&self.appearance.font_ui);
        self.appearance.font_mono = clean_font(&self.appearance.font_mono);
        self.sync.interval_secs = self.sync.interval_secs.clamp(60, 3600);
        self.sync.max_blob_mb = self.sync.max_blob_mb.clamp(1, 100);
        if !SENSITIVE_EXPIRY_OPTIONS
            .iter()
            .any(|(seconds, _)| *seconds == self.sensitive_expiry_secs)
        {
            self.sensitive_expiry_secs = DEFAULT_SENSITIVE_EXPIRY_SECS;
        }
        self.sync
            .categories
            .retain(|c| SYNC_CATEGORIES.contains(&c.as_str()));
        self.sync.categories.dedup();
        self
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_go_settings_with_null_categories_and_auto_update_preference() {
        let stored = r#"{"hotkey":"Control+Shift+K","max_items":500,"sync":{"categories":null},"disable_auto_update_check":true}"#;
        let settings: Settings = serde_json::from_str(stored).unwrap();
        let settings = settings.sanitized();
        assert_eq!(settings.hotkey, "Control+Shift+K");
        assert_eq!(settings.max_items, 500);
        assert!(settings.sync.categories.is_empty());
        assert!(settings.disable_auto_update_check);
        assert_eq!(
            serde_json::to_value(settings).unwrap()["disable_auto_update_check"],
            true
        );
    }
}
