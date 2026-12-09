# CV Programer

CV Programer is a Rust and CPUI clipboard manager for macOS 13+ and Windows 10+. It records text, code, links, images, and file lists locally. S3 sync is optional.

## Run and build

Install stable Rust. macOS builds require the Xcode Command Line Tools. Windows builds use the MSVC Rust target and Visual Studio C++ Build Tools.

```sh
cargo run --locked
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked
```

The app runs in the tray. Choose **Show Clipboard** or press Cmd+Shift+V on macOS or Ctrl+Shift+V on Windows. Type to search, use Tab or Shift+Tab to change categories, and use the arrow keys to select an item. Enter pastes it back into the original app. F2 opens a preview from search, and Right or Space previews a result after navigating with the arrow keys. Cmd/Ctrl+F returns to search. Delete removes the selected result when search is out of focus. Cmd/Ctrl+P pins the selected item, Cmd/Ctrl+Backspace deletes it, and Cmd/Ctrl+1 through 9 paste from the first nine results. Escape closes the preview or panel. History is grouped under Pinned, Today, Yesterday, and Earlier. Related terminal clips appear together in the unfiltered list. **Pin window** keeps it open when focus moves elsewhere.

If macOS blocks automatic paste, allow CV Programer under **System Settings → Privacy & Security → Accessibility**. The selected item is still copied to the system clipboard.

## Data and sync

The app uses the existing `com.cvprogramer.app` data directory under `~/Library/Application Support` on macOS or `%APPDATA%` on Windows. Quit an earlier copy of CV Programer before switching versions. For development, set `CV_PROGRAMER_DATA_DIR` to a test directory or a copy of existing data. This setting changes the SQLite and image location. S3 credentials still use the system credential store.

Set the bucket and credentials under **Settings → S3 storage**, test the connection, and enable sync. File lists stay local. Other items sync by category or when individually marked for sync.

## Installers

```sh
cargo install cargo-packager --version 0.11.8 --locked
cargo build --release --locked
cargo packager --release --formats dmg --binaries-dir target/release --out-dir dist
```

On Windows, use `--formats nsis`. On macOS, set `MACOSX_DEPLOYMENT_TARGET=13.0` for release builds. The **Rust desktop** GitHub Actions workflow checks macOS Apple Silicon, macOS Intel, and Windows x64. Run it manually to download installers as workflow artifacts.

## Software updates

In **Settings → Software updates**, you can check for updates, download a verified installer, and choose when to restart. Signed builds check automatically at startup and can check again after 24 hours when you open the clipboard panel or Settings. Save changes to turn automatic checks off. On macOS, run the installed app from a writable Applications folder.

Install the first CPUI version manually from GitHub Releases. The CPUI version uses `latest-cpui.json` and its Ed25519 signature. The separate manifest keeps older Viva installations on their original feed, including on macOS 12.

For tagged builds, reuse the existing GitHub Actions variable `VIVA_UPDATE_PUBLIC_KEY` and secret `VIVA_UPDATE_KEY`. The tag must match the Cargo version. CI builds both macOS DMGs and signed ZIPs and the Windows NSIS installer, verifies the update feed with the embedded public key, and uploads everything to a draft release. Publish the draft as the latest stable release to make it discoverable. Builds without the signing settings use manual installation.
