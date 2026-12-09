use std::{
    path::Path,
    process::{Command, Stdio},
};

use super::Result;
use semver::Version;

#[cfg(target_os = "macos")]
pub fn start(artifact: &Path, version: &Version) -> Result<()> {
    use std::{fs, os::unix::fs::PermissionsExt};

    let executable = std::env::current_exe()?;
    let bundle = executable
        .ancestors()
        .nth(3)
        .filter(|path| path.extension().is_some_and(|ext| ext == "app"))
        .ok_or("Run the installed application from a writable Applications folder.")?;
    if plist_value(bundle, "CFBundleIdentifier")? != super::APP {
        return Err("The running app bundle has an unexpected identifier".into());
    }
    let parent = bundle
        .parent()
        .ok_or("Missing application parent directory")?;
    let stage = tempfile::Builder::new()
        .prefix(".cv-programer-update-")
        .tempdir_in(parent)
        .map_err(|_| "Move CV Programer to a writable Applications folder and try again.")?;
    let staged = unpack(artifact, stage.path())?;
    if plist_value(&staged, "CFBundleIdentifier")? != super::APP
        || plist_value(&staged, "CFBundleShortVersionString")? != version.to_string()
    {
        return Err("The update bundle does not match the signed feed".into());
    }
    if !Command::new("/usr/bin/codesign")
        .args(["--verify", "--deep", "--strict"])
        .arg(&staged)
        .status()?
        .success()
    {
        return Err("The update bundle failed macOS code signature verification".into());
    }
    let script = stage.path().join("install.sh");
    fs::write(&script, MAC_INSTALL)?;
    fs::set_permissions(&script, fs::Permissions::from_mode(0o700))?;
    let _child = Command::new("/bin/sh")
        .arg(script)
        .arg(std::process::id().to_string())
        .arg(bundle)
        .arg(staged)
        .arg(stage.path())
        .current_dir("/")
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()?;
    let _ = stage.keep();
    Ok(())
}

#[cfg(target_os = "macos")]
fn plist_value(bundle: &Path, key: &str) -> Result<String> {
    let output = Command::new("/usr/bin/plutil")
        .args(["-extract", key, "raw", "-o", "-"])
        .arg(bundle.join("Contents/Info.plist"))
        .output()?;
    if !output.status.success() {
        return Err("Could not read application bundle metadata".into());
    }
    Ok(String::from_utf8(output.stdout)?.trim().into())
}

#[cfg(target_os = "macos")]
fn unpack(artifact: &Path, stage: &Path) -> Result<std::path::PathBuf> {
    use std::{fs, io, os::unix::fs::PermissionsExt};

    let mut archive = zip::ZipArchive::new(fs::File::open(artifact)?)?;
    let mut root = None;
    let mut remaining = 512 * 1024 * 1024u64;
    if archive.len() > 4096 {
        return Err("Too many files in the update archive".into());
    }
    for index in 0..archive.len() {
        let mut entry = archive.by_index(index)?;
        let relative = entry
            .enclosed_name()
            .ok_or("Invalid path in update archive")?;
        if relative
            .components()
            .any(|part| !matches!(part, std::path::Component::Normal(_)))
        {
            return Err("Invalid path in update archive".into());
        }
        let first = Path::new(relative.iter().next().ok_or("Empty update archive entry")?);
        if first.extension().is_none_or(|ext| ext != "app")
            || root.as_deref().is_some_and(|known| known != first)
        {
            return Err("Expected a single application bundle in the update archive".into());
        }
        root.get_or_insert_with(|| first.to_owned());
        if let Some(mode) = entry.unix_mode()
            && !matches!(mode & 0o170000, 0 | 0o040000 | 0o100000)
        {
            return Err("Unsupported file type in update archive".into());
        }
        let destination = stage.join(relative);
        if entry.is_dir() {
            fs::create_dir_all(destination)?;
        } else {
            remaining = remaining
                .checked_sub(entry.size())
                .ok_or("Expanded update archive is too large")?;
            fs::create_dir_all(destination.parent().ok_or("Missing entry parent")?)?;
            let mut file = fs::File::create_new(&destination)?;
            let expected = entry.size();
            let copied = io::copy(&mut io::Read::take(&mut entry, expected + 1), &mut file)?;
            if copied != expected {
                return Err("Invalid file length in update archive".into());
            }
            fs::set_permissions(
                destination,
                fs::Permissions::from_mode(entry.unix_mode().unwrap_or(0o644) & 0o777),
            )?;
        }
    }
    Ok(stage.join(root.ok_or("The update archive is empty")?))
}

#[cfg(target_os = "macos")]
const MAC_INSTALL: &str = r#"
set -eu
parent=$1
bundle=$2
payload=$3
stage=$4
backup="$stage/previous.app"
preserve=0
trap 'if [ "$preserve" -eq 0 ]; then /bin/rm -rf "$stage"; fi' EXIT
waited=0
while kill -0 "$parent" 2>/dev/null; do
    [ "$waited" -lt 60 ] || exit 1
    /bin/sleep 1
    waited=$((waited + 1))
done
/bin/mv "$bundle" "$backup"
preserve=1
if /bin/mv "$payload" "$bundle"; then
    if /usr/bin/open -n "$bundle"; then
        preserve=0
        exit 0
    fi
    /bin/mv "$bundle" "$payload"
fi
/bin/mv "$backup" "$bundle"
preserve=0
/usr/bin/open -n "$bundle"
exit 1
"#;

#[cfg(windows)]
pub fn start(artifact: &Path, _version: &Version) -> Result<()> {
    use std::os::windows::process::CommandExt;
    let current = std::env::current_exe()?;
    let install_dir = current.parent().ok_or("Missing installation directory")?;
    let _probe = tempfile::NamedTempFile::new_in(install_dir)
        .map_err(|_| "The installation directory is not writable.")?;
    Command::new("powershell.exe")
        .args([
            "-NoProfile",
            "-NonInteractive",
            "-WindowStyle",
            "Hidden",
            "-Command",
            WINDOWS_INSTALL,
        ])
        .env("CVP_UPDATE_PARENT", std::process::id().to_string())
        .env("CVP_UPDATE_INSTALLER", artifact)
        .env("CVP_UPDATE_APP", current)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .creation_flags(0x08000000)
        .spawn()?;
    Ok(())
}

#[cfg(windows)]
const WINDOWS_INSTALL: &str = r#"
$ErrorActionPreference = 'Stop'
$old = Get-Process -Id ([int]$env:CVP_UPDATE_PARENT) -ErrorAction SilentlyContinue
if ($old) { $old | Wait-Process -Timeout 60 }
$signature = Get-AuthenticodeSignature -LiteralPath $env:CVP_UPDATE_INSTALLER
if ($signature.Status -notin @('Valid','NotSigned')) { throw 'Invalid installer signature' }
$result = Start-Process -FilePath $env:CVP_UPDATE_INSTALLER -ArgumentList '/S' -Wait -PassThru
Start-Process -FilePath $env:CVP_UPDATE_APP
if ($result.ExitCode -eq 0) {
    Remove-Item -LiteralPath (Split-Path -Parent $env:CVP_UPDATE_INSTALLER) -Recurse -Force
}
"#;

#[cfg(all(test, target_os = "macos"))]
mod tests {
    use super::*;
    use std::{fs::File, io::Write};
    use zip::{ZipWriter, write::SimpleFileOptions};

    #[test]
    fn stages_bundle_files_and_rejects_parent_components() {
        let temp = tempfile::tempdir().unwrap();
        let file = temp.path().join("update.zip");
        let stage = temp.path().join("stage");
        let write_archive = |path: &str| {
            let mut zip = ZipWriter::new(File::create(&file).unwrap());
            zip.start_file(path, SimpleFileOptions::default().unix_permissions(0o755))
                .unwrap();
            zip.write_all(b"test payload").unwrap();
            zip.finish().unwrap();
        };
        write_archive("CV Programer.app/Contents/MacOS/cv-programer");
        let bundle = unpack(&file, &stage).unwrap();
        assert_eq!(
            std::fs::read(bundle.join("Contents/MacOS/cv-programer")).unwrap(),
            b"test payload"
        );
        write_archive("CV Programer.app/../unexpected");
        assert!(unpack(&file, &stage).is_err());
    }
}
