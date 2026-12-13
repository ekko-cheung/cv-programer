#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

mod app;
mod classify;
mod clipboard_metadata;
mod desktop;
mod expiry;
mod panel;
mod panel_preview;
mod s3;
mod settings;
mod settings_view;
#[cfg(windows)]
mod single_instance;
#[cfg(target_os = "macos")]
#[path = "single_instance_macos.rs"]
mod single_instance;
mod store;
mod syncer;
mod updates;
mod watcher;

use app::AppState;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    #[cfg(windows)]
    let Some(_instance) = single_instance::acquire()? else {
        return Ok(());
    };
    #[cfg(target_os = "macos")]
    let Some(_instance) = single_instance::acquire(
        &directories::BaseDirs::new()
            .ok_or("Cannot resolve the application data directory")?
            .data_dir()
            .join("com.cvprogramer.app"),
    )?
    else {
        return Ok(());
    };
    let data_dir = std::env::var_os("CV_PROGRAMER_DATA_DIR")
        .map(std::path::PathBuf::from)
        .or_else(|| {
            directories::BaseDirs::new().map(|dirs| dirs.data_dir().join("com.cvprogramer.app"))
        })
        .ok_or("Cannot resolve the application data directory")?;
    let state = AppState::open(&data_dir)?;
    cpui::run_in_background(
        cpui::Options::new("CV Programer"),
        app::DesktopApp::new(state),
    )?;
    Ok(())
}
