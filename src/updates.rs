mod install;

use std::{
    fs::File,
    io::{self, Read, Write},
    path::{Path, PathBuf},
    time::{Duration, Instant},
};

use base64::{Engine, engine::general_purpose::STANDARD};
use ed25519_dalek::{Signature, VerifyingKey};
use semver::Version;
use serde::Deserialize;
use sha2::{Digest, Sha256};
use url::Url;

pub const RELEASES: &str = "https://github.com/ekko-cheung/cv-programer/releases";
const APP: &str = "com.cvprogramer.app";
const LIMIT: u64 = 256 * 1024 * 1024;
const CHECK_INTERVAL: Duration = Duration::from_secs(24 * 60 * 60);
type Result<T> = std::result::Result<T, Box<dyn std::error::Error>>;

#[derive(Clone, Copy)]
pub enum Action {
    Check,
    Download,
    Install,
    Releases,
}

pub enum Outcome {
    Checked(bool, std::result::Result<Option<Box<Release>>, String>),
    Downloaded(std::result::Result<tempfile::TempDir, String>),
    Installed(std::result::Result<(), String>),
}

#[derive(Deserialize)]
struct Feed {
    schema: u32,
    app: String,
    #[serde(default)]
    channel: String,
    expires: Option<chrono::DateTime<chrono::Utc>>,
    latest: Latest,
}

#[derive(Deserialize)]
struct Latest {
    version: Version,
    assets: Vec<Asset>,
}

#[derive(Clone, Deserialize)]
struct Asset {
    os: String,
    arch: String,
    format: String,
    url: Url,
    size: u64,
    sha256: String,
}

#[derive(Clone)]
pub struct Release {
    version: Version,
    asset: Asset,
}

impl Release {
    fn file(&self, dir: &Path) -> PathBuf {
        dir.join(if self.asset.format == "nsis" {
            "setup.exe"
        } else {
            "update.zip"
        })
    }
}

pub struct Updates {
    key: Option<VerifyingKey>,
    pub message: String,
    pub busy: bool,
    pub installing: bool,
    release: Option<Box<Release>>,
    downloaded: Option<tempfile::TempDir>,
    last_check: Option<Instant>,
    last_notified: Option<Version>,
}

impl Updates {
    pub fn new() -> Self {
        let (key, message) = match option_env!("CV_PROGRAMER_UPDATE_PUBLIC_KEY")
            .filter(|key| !key.trim().is_empty())
        {
            Some(key) => match parse_key(key) {
                Ok(key) => (Some(key), String::new()),
                Err(_) => (None, "Invalid update signing key.".into()),
            },
            None => (
                None,
                "This build uses manual installation from GitHub Releases.".into(),
            ),
        };
        Self {
            key,
            message,
            busy: false,
            installing: false,
            release: None,
            downloaded: None,
            last_check: None,
            last_notified: None,
        }
    }

    pub fn configured(&self) -> bool {
        self.key.is_some()
    }
    pub fn available(&self) -> bool {
        self.release.is_some()
    }
    pub fn ready(&self) -> bool {
        self.downloaded.is_some()
    }

    pub fn check(&mut self, manual: bool) -> Option<impl FnOnce() -> Outcome + Send + 'static> {
        let key = self.key?;
        if self.busy
            || (!manual
                && self
                    .last_check
                    .is_some_and(|last| last.elapsed() < CHECK_INTERVAL))
        {
            return None;
        }
        self.last_check = Some(Instant::now());
        self.busy = true;
        self.message = "Checking for updates…".into();
        Some(move || Outcome::Checked(!manual, check(&key).map_err(|error| error.to_string())))
    }

    pub fn download(&mut self) -> Option<impl FnOnce() -> Outcome + Send + 'static> {
        if self.busy {
            return None;
        }
        let release = self.release.clone()?;
        self.busy = true;
        self.message = "Downloading and verifying update…".into();
        Some(move || Outcome::Downloaded(download(&release).map_err(|error| error.to_string())))
    }

    pub fn install(&mut self) -> Option<impl FnOnce() -> Outcome + Send + 'static> {
        if self.busy {
            return None;
        }
        let release = self.release.clone()?;
        let directory = self.downloaded.take()?;
        self.busy = true;
        self.message = "Preparing to restart…".into();
        self.installing = true;
        Some(move || {
            let path = release.file(directory.path());
            let result = verify(&path, &release.asset)
                .and_then(|()| install::start(&path, &release.version));
            // On Windows the helper opens the installer after this process exits.
            if result.is_ok() && cfg!(windows) {
                let _ = directory.keep();
            }
            Outcome::Installed(result.map_err(|error| error.to_string()))
        })
    }

    pub fn take_notification(&mut self) -> Option<String> {
        let version = &self.release.as_ref()?.version;
        if self.last_notified.as_ref() == Some(version) {
            return None;
        }
        self.last_notified = Some(version.clone());
        Some(format!(
            "Version {version} is available. Open Settings to update."
        ))
    }

    pub fn complete(&mut self, outcome: Outcome) -> bool {
        self.busy = false;
        self.installing = false;
        match outcome {
            Outcome::Checked(_, Ok(release)) => {
                if !matches!((&self.release, &release), (Some(old), Some(new))
                    if old.version == new.version && old.asset.sha256 == new.asset.sha256)
                {
                    self.downloaded = None;
                }
                self.release = release;
                self.message = match &self.release {
                    Some(next) if self.downloaded.is_some() => {
                        format!("Version {} is ready to install.", next.version)
                    }
                    Some(next) => format!("Version {} is available.", next.version),
                    None => "You're up to date.".into(),
                };
            }
            Outcome::Downloaded(Ok(directory)) => {
                self.downloaded = Some(directory);
                self.message = "Update verified and ready to install.".into();
            }
            Outcome::Installed(Ok(())) => return true,
            Outcome::Checked(_, Err(error)) => {
                self.message = format!("Update check failed: {error}")
            }
            Outcome::Downloaded(Err(error)) => self.message = format!("Download failed: {error}"),
            Outcome::Installed(Err(error)) => {
                self.message = format!("Installation failed: {error}")
            }
        }
        false
    }
}

fn parse_key(encoded: &str) -> Result<VerifyingKey> {
    let key: [u8; 32] = STANDARD
        .decode(encoded.trim())?
        .try_into()
        .map_err(|_| "Expected a 32-byte public key")?;
    Ok(VerifyingKey::from_bytes(&key)?)
}

fn https(url: &Url) -> bool {
    url.scheme() == "https"
        && url.host_str().is_some()
        && url.username().is_empty()
        && url.password().is_none()
}

fn get(mut url: Url, timeout: Duration) -> Result<attohttpc::Response> {
    for _ in 0..8 {
        if !https(&url) {
            return Err("Update URL must use HTTPS".into());
        }
        let response = attohttpc::get(url.as_str())
            .follow_redirects(false)
            .timeout(timeout)
            .send()?;
        if response.status().is_redirection() {
            let location = response
                .headers()
                .get("location")
                .ok_or("Missing update redirect")?;
            url = url.join(location.to_str()?)?;
        } else if response.is_success() {
            return Ok(response);
        } else {
            return Err(format!("Server returned HTTP {}", response.status()).into());
        }
    }
    Err("Too many update redirects".into())
}

fn small_response(url: &str, limit: u64) -> Result<Vec<u8>> {
    let mut bytes = Vec::new();
    get(Url::parse(url)?, Duration::from_secs(20))?
        .take(limit + 1)
        .read_to_end(&mut bytes)?;
    if bytes.len() as u64 > limit {
        return Err("Update response is too large".into());
    }
    Ok(bytes)
}

fn check(key: &VerifyingKey) -> Result<Option<Box<Release>>> {
    let feed = small_response(
        &format!("{RELEASES}/latest/download/latest-cpui.json"),
        1024 * 1024,
    )?;
    let signature = small_response(
        &format!("{RELEASES}/latest/download/latest-cpui.json.sig"),
        256,
    )?;
    let os = if cfg!(target_os = "macos") {
        "darwin"
    } else {
        "windows"
    };
    let arch = if cfg!(target_arch = "aarch64") {
        "arm64"
    } else {
        "amd64"
    };
    let current: Version = env!("CARGO_PKG_VERSION").parse()?;
    select(
        key,
        &feed,
        std::str::from_utf8(&signature)?,
        &current,
        os,
        arch,
    )
}

fn select(
    key: &VerifyingKey,
    bytes: &[u8],
    signature: &str,
    current: &Version,
    os: &str,
    arch: &str,
) -> Result<Option<Box<Release>>> {
    let signature = Signature::from_slice(&STANDARD.decode(signature.trim())?)?;
    key.verify_strict(bytes, &signature)?;
    let feed: Feed = serde_json::from_slice(bytes)?;
    if feed.schema != 1 || feed.app != APP || !matches!(feed.channel.as_str(), "" | "stable") {
        return Err("Unexpected update feed".into());
    }
    if feed
        .expires
        .is_some_and(|expires| expires <= chrono::Utc::now())
    {
        return Err("The update feed has expired".into());
    }
    let Latest { version, assets } = feed.latest;
    if !version.pre.is_empty() || version.cmp_precedence(current).is_le() {
        return Ok(None);
    }
    let format = if os == "darwin" { "zip" } else { "nsis" };
    let mut matching = assets
        .into_iter()
        .filter(|asset| asset.os == os && asset.arch == arch && asset.format == format);
    let asset = matching
        .next()
        .ok_or("No update for this operating system and architecture")?;
    if matching.next().is_some()
        || !https(&asset.url)
        || asset.size == 0
        || asset.size > LIMIT
        || asset.sha256.len() != 64
        || !asset.sha256.bytes().all(|byte| byte.is_ascii_hexdigit())
    {
        return Err("Invalid update download information".into());
    }
    Ok(Some(Box::new(Release { version, asset })))
}

fn download(release: &Release) -> Result<tempfile::TempDir> {
    let dir = tempfile::Builder::new()
        .prefix("cv-programer-update-")
        .tempdir()?;
    let path = release.file(dir.path());
    let mut file = File::create_new(&path)?;
    let response = get(release.asset.url.clone(), Duration::from_secs(15 * 60))?;
    copy_verified(response, &mut file, &release.asset)?;
    file.sync_all()?;
    Ok(dir)
}

fn verify(path: &Path, asset: &Asset) -> Result<()> {
    let file = File::open(path)?;
    copy_verified(file, &mut io::sink(), asset)
}

fn copy_verified(reader: impl Read, writer: &mut impl Write, asset: &Asset) -> Result<()> {
    let mut hash = Sha256::new();
    let mut reader = reader.take(asset.size + 1);
    let mut total = 0;
    let mut buffer = [0u8; 32 * 1024];
    loop {
        let length = reader.read(&mut buffer)?;
        if length == 0 {
            break;
        }
        total += length as u64;
        if total > asset.size {
            return Err("Update size does not match the signed feed".into());
        }
        hash.update(&buffer[..length]);
        writer.write_all(&buffer[..length])?;
    }
    if total != asset.size
        || !crate::watcher::hex(&hash.finalize()).eq_ignore_ascii_case(&asset.sha256)
    {
        return Err("Update checksum or length does not match the signed feed".into());
    }
    Ok(())
}

pub fn view_releases() -> Result<()> {
    #[cfg(target_os = "macos")]
    std::process::Command::new("/usr/bin/open")
        .arg(RELEASES)
        .spawn()?;
    #[cfg(windows)]
    std::process::Command::new("rundll32.exe")
        .args(["url.dll,FileProtocolHandler", RELEASES])
        .spawn()?;
    Ok(())
}

pub fn notify(message: &str) {
    let mut notification = notify_rust::Notification::new();
    notification.summary("CV Programer").body(message);
    #[cfg(windows)]
    notification.app_id(APP);
    if let Err(error) = notification.show() {
        eprintln!("Could not send update notification: {error}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use ed25519_dalek::{Signer, SigningKey};

    const CONTENT: &[u8] = b"application package";

    fn feed() -> serde_json::Value {
        serde_json::json!({
            "schema": 1, "app": APP, "channel": "stable",
            "latest": {"version": "0.2.3", "assets": [
                {"os": "darwin", "arch": "arm64", "format": "zip",
                 "url": "https://example.com/arm64.zip", "size": CONTENT.len(),
                 "sha256": crate::watcher::hex(&Sha256::digest(CONTENT))},
                {"os": "windows", "arch": "amd64", "format": "nsis",
                 "url": "https://example.com/setup.exe", "size": CONTENT.len(),
                 "sha256": crate::watcher::hex(&Sha256::digest(CONTENT))}
            ]}
        })
    }

    fn signed(feed: &serde_json::Value) -> (VerifyingKey, Vec<u8>, String) {
        let key = SigningKey::from_bytes(&[17; 32]);
        let bytes = serde_json::to_vec(feed).unwrap();
        let signature = STANDARD.encode(key.sign(&bytes).to_bytes());
        (key.verifying_key(), bytes, signature)
    }

    #[test]
    fn signed_feed_selects_platform_and_rejects_changed_content() {
        let (key, mut bytes, signature) = signed(&feed());
        let current = Version::new(0, 2, 2);
        let next = select(&key, &bytes, &signature, &current, "darwin", "arm64")
            .unwrap()
            .unwrap();
        assert_eq!(next.asset.format, "zip");
        let next = select(&key, &bytes, &signature, &current, "windows", "amd64")
            .unwrap()
            .unwrap();
        assert_eq!(next.asset.format, "nsis");
        assert!(
            select(&key, &bytes, &signature, &next.version, "windows", "amd64")
                .unwrap()
                .is_none()
        );
        assert!(select(&key, &bytes, &signature, &current, "darwin", "amd64").is_err());
        bytes.push(b' ');
        assert!(select(&key, &bytes, &signature, &current, "darwin", "arm64").is_err());
    }

    #[test]
    fn checks_expiry_transport_and_archive_digest() {
        let mut value = feed();
        value["latest"]["assets"][0]["url"] = "http://example.com/arm64.zip".into();
        let (key, bytes, signature) = signed(&value);
        let current = Version::new(0, 2, 2);
        assert!(select(&key, &bytes, &signature, &current, "darwin", "arm64").is_err());

        let mut value = feed();
        value["expires"] = "2000-01-01T00:00:00Z".into();
        let (key, bytes, signature) = signed(&value);
        assert!(select(&key, &bytes, &signature, &current, "darwin", "arm64").is_err());

        let (key, bytes, signature) = signed(&feed());
        let next = select(&key, &bytes, &signature, &current, "darwin", "arm64")
            .unwrap()
            .unwrap();
        assert!(copy_verified(CONTENT, &mut io::sink(), &next.asset).is_ok());
        assert!(copy_verified(&b"application packagE"[..], &mut io::sink(), &next.asset).is_err());
        assert!(copy_verified(&b"application package!"[..], &mut io::sink(), &next.asset).is_err());
    }
}
