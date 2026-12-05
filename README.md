# CV Programer

CV Programer is a Go and Viva desktop clipboard manager for macOS and Windows. It saves text, code, links, images, and file lists. History stays local unless you configure S3 sync.

## Run and build

Install Go 1.26 or newer. Use Go 1.26 for releases targeting macOS 12, as the release workflow does. macOS builds require Xcode Command Line Tools. Windows installers require NSIS.

```sh
go run .
go vet ./...
go tool viva vet
go test ./... -count=1
```

```sh
go tool viva package --target darwin --arch arm64 --format dmg
go tool viva package --target darwin --arch amd64 --format dmg
go tool viva package --target windows --arch amd64 --format nsis
```

GitHub Actions runs the Go and Viva checks on macOS Apple Silicon, macOS Intel, and Windows x64 for pushes and pull requests to `main`. Push a `vX.Y.Z` tag to build both macOS DMGs and the Windows NSIS installer and attach them to a draft release. Run the workflow manually to download the installers as workflow artifacts.

## Use the clipboard panel

- On macOS, choose **Show Clipboard** from the menu bar or press **Cmd+Shift+V**.
- On Windows, left-click the tray icon or press **Ctrl+Shift+V**.
- Start typing to search. Use Cmd/Ctrl+F to return to search and Tab or Shift+Tab to change categories. Up and Down select a result. Right or Space previews the focused result, F2 opens a preview from search, Enter pastes, and Delete removes the focused item. Escape closes the preview or panel. Cmd/Ctrl+P pins the selected item, and Cmd/Ctrl+1 through 9 paste from the first nine results.
- **Keep window on top** keeps the panel visible when it loses focus. Pinning a history item keeps it when older history is pruned.

On macOS, allow CV Programer under **System Settings → Privacy & Security → Accessibility** to enable automatic paste. If automatic paste is unavailable, the selected item is still on the system clipboard.

## Upgrade from 0.1.x

Quit the previous version before opening the Viva build. The app opens the existing `clipboard.db` and reads the images in `blobs/` under:

- macOS: `~/Library/Application Support/com.cvprogramer.app`
- Windows: `%APPDATA%\com.cvprogramer.app`

The app uses the same Keychain or Credential Manager entry for the S3 secret. macOS uses a solid light or dark panel. Windows offers Acrylic where the system supports it.
