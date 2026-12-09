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

The app runs in the tray. Choose **Show Clipboard** or press Cmd+Shift+V on macOS or Ctrl+Shift+V on Windows. Type to search, use Tab or Shift+Tab to change categories, and use the arrow keys to select an item. Enter pastes it back into the original app. Cmd/Ctrl+P pins the selected item, Cmd/Ctrl+Backspace deletes it, and Cmd/Ctrl+1 through 9 paste from the first nine results. Escape closes the panel. **Pin window** keeps it open when focus moves elsewhere.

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
