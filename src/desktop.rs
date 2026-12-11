use crate::app::{Event, Events};
use global_hotkey::{GlobalHotKeyEvent, GlobalHotKeyManager, HotKeyState, hotkey::HotKey};
use tray_icon::{
    Icon, MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent,
    menu::{Menu, MenuEvent, MenuItem},
};

pub struct Desktop {
    manager: Option<GlobalHotKeyManager>,
    registered: Option<HotKey>,
    _tray: Option<TrayIcon>,
}

impl Desktop {
    pub fn new(events: &Events) -> Self {
        let hotkeys = events.clone();
        GlobalHotKeyEvent::set_event_handler(Some(move |event: GlobalHotKeyEvent| {
            if event.state == HotKeyState::Pressed {
                hotkeys.send(Event::Hotkey(event.id));
            }
        }));
        let manager = GlobalHotKeyManager::new()
            .map_err(|error| {
                events.send(Event::Error(format!(
                    "Cannot initialize shortcuts: {error}"
                )))
            })
            .ok();
        let tray = create_tray(events)
            .map_err(|error| {
                events.send(Event::DesktopError(format!(
                    "Cannot initialize tray: {error}"
                )))
            })
            .ok();
        Self {
            manager,
            registered: None,
            _tray: tray,
        }
    }

    pub fn handles(&self, id: u32) -> bool {
        self.registered.is_some_and(|shortcut| shortcut.id() == id)
    }

    pub fn register(&mut self, accelerator: &str) -> Result<(), String> {
        let next = accelerator
            .parse::<HotKey>()
            .map_err(|error| error.to_string())?;
        if self.registered == Some(next) {
            return Ok(());
        }
        let manager = self
            .manager
            .as_ref()
            .ok_or("Global shortcuts are unavailable")?;
        manager
            .register(next)
            .map_err(|error| format!("Cannot register {accelerator}: {error}"))?;
        if let Some(previous) = self.registered
            && let Err(error) = manager.unregister(previous)
        {
            let _ = manager.unregister(next);
            return Err(error.to_string());
        }
        self.registered = Some(next);
        Ok(())
    }
}

fn create_tray(events: &Events) -> Result<TrayIcon, Box<dyn std::error::Error>> {
    let menu = Menu::new();
    let show = MenuItem::with_id("clipboard", "Show Clipboard", true, None);
    let settings = MenuItem::with_id("settings", "Settings…", true, None);
    let quit = MenuItem::with_id("quit", "Quit", true, None);
    menu.append_items(&[&show, &settings, &quit])?;

    let menu_events = events.clone();
    MenuEvent::set_event_handler(Some(move |event: MenuEvent| {
        let action = match event.id.as_ref() {
            "clipboard" => Event::TogglePanel,
            "settings" => Event::Settings,
            "quit" => Event::Quit,
            _ => return,
        };
        menu_events.send(action);
    }));
    let clicks = events.clone();
    TrayIconEvent::set_event_handler(Some(move |event: TrayIconEvent| {
        if matches!(
            event,
            TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            }
        ) {
            clicks.send(Event::TogglePanel);
        }
    }));
    let png = if cfg!(target_os = "macos") {
        include_bytes!("../icons/tray.png").as_slice()
    } else {
        include_bytes!("../icons/icon.png").as_slice()
    };
    let icon = image::load_from_memory_with_format(png, image::ImageFormat::Png)?.into_rgba8();
    let (width, height) = icon.dimensions();
    Ok(TrayIconBuilder::new()
        .with_menu(Box::new(menu))
        .with_menu_on_left_click(false)
        .with_icon_as_template(cfg!(target_os = "macos"))
        .with_tooltip("CV Programer")
        .with_icon(Icon::from_rgba(icon.into_raw(), width, height)?)
        .build()?)
}

#[cfg(target_os = "macos")]
pub fn setup() {
    use objc2_app_kit::{NSApplication, NSApplicationActivationPolicy};
    if let Some(main) = objc2::MainThreadMarker::new() {
        NSApplication::sharedApplication(main)
            .setActivationPolicy(NSApplicationActivationPolicy::Accessory);
    }
}

#[cfg(not(target_os = "macos"))]
pub fn setup() {}

#[cfg(target_os = "macos")]
type NativeTarget = i32;

#[cfg(target_os = "windows")]
type NativeTarget = isize;

#[derive(Clone, Copy)]
pub struct PasteTarget(NativeTarget);

#[cfg(target_os = "macos")]
impl PasteTarget {
    pub fn capture() -> Option<Self> {
        let app = objc2_app_kit::NSWorkspace::sharedWorkspace().frontmostApplication()?;
        let pid = app.processIdentifier();
        (pid > 0 && pid as u32 != std::process::id()).then_some(Self(pid))
    }

    pub fn activate(self) {
        use objc2_app_kit::{NSApplicationActivationOptions, NSRunningApplication};
        if let Some(app) = NSRunningApplication::runningApplicationWithProcessIdentifier(self.0) {
            app.activateWithOptions(NSApplicationActivationOptions::empty());
        }
    }

    pub fn is_focused(self) -> bool {
        Self::capture().is_some_and(|active| active.0 == self.0)
    }
}

#[cfg(target_os = "windows")]
impl PasteTarget {
    pub fn capture() -> Option<Self> {
        use windows_sys::Win32::UI::WindowsAndMessaging::{
            GetForegroundWindow, GetWindowThreadProcessId,
        };
        let window = unsafe { GetForegroundWindow() };
        if window.is_null() {
            return None;
        }
        let mut pid = 0;
        unsafe { GetWindowThreadProcessId(window, &mut pid) };
        (pid != 0 && pid != std::process::id()).then_some(Self(window as isize))
    }

    pub fn activate(self) {
        use windows_sys::Win32::UI::WindowsAndMessaging::{IsWindow, SetForegroundWindow};
        let window = self.0 as _;
        unsafe {
            if IsWindow(window) != 0 {
                SetForegroundWindow(window);
            }
        }
    }

    pub fn is_focused(self) -> bool {
        Self::capture().is_some_and(|active| active.0 == self.0)
    }
}

pub fn simulate_paste() -> Result<(), String> {
    use enigo::{Direction, Enigo, Key, Keyboard, Settings};
    let mut input = Enigo::new(&Settings::default()).map_err(|error| error.to_string())?;
    let modifier = if cfg!(target_os = "macos") {
        Key::Meta
    } else {
        Key::Control
    };
    input
        .key(modifier, Direction::Press)
        .map_err(|error| error.to_string())?;
    let paste = input.key(Key::Unicode('v'), Direction::Click);
    let release = input.key(modifier, Direction::Release);
    paste.and(release).map_err(|error| error.to_string())
}

#[cfg(target_os = "macos")]
pub fn glass(ui: &cpui::Ui<'_>) -> bool {
    use cpui::raw_window_handle::{HasWindowHandle, RawWindowHandle};
    use objc2::MainThreadMarker;
    use objc2_app_kit::{
        NSAutoresizingMaskOptions, NSView, NSVisualEffectBlendingMode, NSVisualEffectMaterial,
        NSVisualEffectState, NSVisualEffectView, NSWindowOrderingMode,
    };

    let Some(main) = MainThreadMarker::new() else {
        return false;
    };
    let Ok(handle) = ui.window_handle() else {
        return false;
    };
    let RawWindowHandle::AppKit(handle) = handle.as_raw() else {
        return false;
    };

    // The borrowed AppKit handle keeps the content view valid for this call on the main thread.
    let content = unsafe { handle.ns_view.cast::<NSView>().as_ref() };
    let Some(parent) = (unsafe { content.superview() }) else {
        return false;
    };
    let effect = NSVisualEffectView::initWithFrame(main.alloc(), content.frame());
    effect.setMaterial(NSVisualEffectMaterial::Popover);
    effect.setState(NSVisualEffectState::Active);
    effect.setBlendingMode(NSVisualEffectBlendingMode::BehindWindow);
    effect.setAutoresizingMask(
        NSAutoresizingMaskOptions::ViewWidthSizable | NSAutoresizingMaskOptions::ViewHeightSizable,
    );
    effect.setWantsLayer(true);
    if let Some(layer) = effect.layer() {
        layer.setCornerRadius(16.0);
        layer.setMasksToBounds(true);
    }
    // CPUI draws into a sublayer of the content view. A child view would cover that sublayer.
    parent.addSubview_positioned_relativeTo(&effect, NSWindowOrderingMode::Below, Some(content));
    true
}

#[cfg(target_os = "windows")]
pub fn glass(ui: &cpui::Ui<'_>) -> bool {
    if window_vibrancy::apply_acrylic(ui, Some((0, 0, 0, 0))).is_err() {
        return false;
    }
    if round_window_region(ui) {
        true
    } else {
        let _ = window_vibrancy::clear_acrylic(ui);
        false
    }
}

#[cfg(target_os = "windows")]
fn round_window_region(ui: &cpui::Ui<'_>) -> bool {
    use cpui::raw_window_handle::{HasWindowHandle, RawWindowHandle};
    use windows_sys::Win32::{
        Foundation::RECT,
        Graphics::Gdi::{CreateRoundRectRgn, DeleteObject, SetWindowRgn},
        UI::WindowsAndMessaging::GetWindowRect,
    };

    let Ok(handle) = ui.window_handle() else {
        return false;
    };
    let RawWindowHandle::Win32(handle) = handle.as_raw() else {
        return false;
    };
    let hwnd = handle.hwnd.get() as _;
    let mut rect = RECT::default();
    if unsafe { GetWindowRect(hwnd, &mut rect) } == 0 {
        return false;
    }
    let width = rect.right - rect.left;
    let height = rect.bottom - rect.top;
    if width <= 0 || height <= 0 {
        return false;
    }

    let diameter = (32.0 * ui.scale_factor()).round() as i32;
    let region = unsafe { CreateRoundRectRgn(0, 0, width, height, diameter, diameter) };
    if region.is_null() {
        return false;
    }
    if unsafe { SetWindowRgn(hwnd, region, 1) } == 0 {
        unsafe { DeleteObject(region) };
        return false;
    }
    true
}
