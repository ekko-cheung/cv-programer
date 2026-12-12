use cpui::raw_window_handle::{HasWindowHandle, RawWindowHandle};
use windows::{
    System::{DispatcherQueue, DispatcherQueueController},
    UI::Composition::{Compositor, Desktop::DesktopWindowTarget},
    Win32::{
        Foundation::{HWND, LPARAM, LRESULT, RECT, WPARAM},
        Graphics::Dwm::{DWMWA_USE_HOSTBACKDROPBRUSH, DwmSetWindowAttribute},
        System::WinRT::{
            Composition::ICompositorDesktopInterop, CreateDispatcherQueueController, DQTAT_COM_STA,
            DQTYPE_THREAD_CURRENT, DispatcherQueueOptions,
        },
        UI::{
            Shell::{DefSubclassProc, RemoveWindowSubclass, SetWindowSubclass},
            WindowsAndMessaging::{
                CreateWindowExW, DestroyWindow, GetWindowRect, IsWindowVisible, SWP_HIDEWINDOW,
                SWP_NOACTIVATE, SWP_SHOWWINDOW, SetWindowPos, WM_NCDESTROY, WM_WINDOWPOSCHANGED,
                WS_EX_NOACTIVATE, WS_EX_NOREDIRECTIONBITMAP, WS_EX_TOOLWINDOW, WS_EX_TOPMOST,
                WS_EX_TRANSPARENT, WS_POPUP,
            },
        },
    },
    core::{Interface, Result, w},
};
use windows_numerics::Vector2;

thread_local! {
    // The dispatcher belongs to the UI thread and survives panel reopenings.
    static QUEUE: Result<DispatcherQueueController> = unsafe {
        CreateDispatcherQueueController(DispatcherQueueOptions {
            dwSize: size_of::<DispatcherQueueOptions>() as u32,
            threadType: DQTYPE_THREAD_CURRENT,
            apartmentType: DQTAT_COM_STA,
        })
    };
}

#[derive(Default)]
pub struct Glass {
    dimensions: Option<(f32, f32, f32)>,
    target: Option<DesktopWindowTarget>,
}

impl Glass {
    pub fn show(&mut self, ui: &cpui::Ui<'_>, radius: f32) -> bool {
        let (width, height) = ui.window_size();
        let scale = ui.scale_factor();
        let dimensions = (width, height, scale);
        if self.dimensions != Some(dimensions) {
            let Ok(handle) = ui.window_handle() else {
                return false;
            };
            let RawWindowHandle::Win32(handle) = handle.as_raw() else {
                return false;
            };
            let panel = HWND(handle.hwnd.get() as _);
            self.dimensions = Some(dimensions);
            let size = Vector2 {
                X: (width * scale).round(),
                Y: (height * scale).round(),
            };
            let result = match &self.target {
                Some(target) => draw(target, size, radius * scale),
                None => {
                    install(panel, size, radius * scale).map(|target| self.target = Some(target))
                }
            };
            if let Err(error) = result {
                eprintln!("Could not draw glass background: {error}");
                return false;
            }
        }
        self.target.is_some()
    }
}

fn position(panel: HWND, background: HWND) -> Result<()> {
    let mut rect = RECT::default();
    unsafe {
        GetWindowRect(panel, &mut rect)?;
        let visibility = if IsWindowVisible(panel).as_bool() {
            SWP_SHOWWINDOW
        } else {
            SWP_HIDEWINDOW
        };
        SetWindowPos(
            background,
            Some(panel),
            rect.left,
            rect.top,
            rect.right - rect.left,
            rect.bottom - rect.top,
            SWP_NOACTIVATE | visibility,
        )
    }
}

fn install(panel: HWND, size: Vector2, radius: f32) -> Result<DesktopWindowTarget> {
    let hwnd = unsafe {
        CreateWindowExW(
            WS_EX_NOREDIRECTIONBITMAP
                | WS_EX_TRANSPARENT
                | WS_EX_NOACTIVATE
                | WS_EX_TOOLWINDOW
                | WS_EX_TOPMOST,
            w!("STATIC"),
            None,
            WS_POPUP,
            0,
            0,
            size.X as i32,
            size.Y as i32,
            None,
            None,
            None,
            None,
        )?
    };
    let result = (|| {
        let target = attach(hwnd)?;
        draw(&target, size, radius)?;
        position(panel, hwnd)?;
        unsafe {
            SetWindowSubclass(panel, Some(panel_proc), 1, hwnd.0 as usize).ok()?;
        }
        Ok(target)
    })();
    if result.is_err() {
        unsafe {
            let _ = DestroyWindow(hwnd);
        }
    }
    result
}

// Keep the non-activating background immediately below the CPUI layered bitmap.
unsafe extern "system" fn panel_proc(
    panel: HWND,
    msg: u32,
    wp: WPARAM,
    lp: LPARAM,
    _: usize,
    data: usize,
) -> LRESULT {
    let background = HWND(data as _);
    unsafe {
        match msg {
            WM_WINDOWPOSCHANGED => {
                let _ = position(panel, background);
            }
            WM_NCDESTROY => {
                let _ = RemoveWindowSubclass(panel, Some(panel_proc), 1);
                let _ = DestroyWindow(background);
            }
            _ => {}
        }
        DefSubclassProc(panel, msg, wp, lp)
    }
}

fn attach(hwnd: HWND) -> Result<DesktopWindowTarget> {
    let enabled = 1i32;
    unsafe {
        DwmSetWindowAttribute(
            hwnd,
            DWMWA_USE_HOSTBACKDROPBRUSH,
            (&enabled as *const i32).cast(),
            size_of_val(&enabled) as u32,
        )?;
    }
    if DispatcherQueue::GetForCurrentThread().is_err() {
        QUEUE.with(|queue| queue.as_ref().map(|_| ()).map_err(Clone::clone))?;
    }
    let compositor = Compositor::new()?;
    let interop: ICompositorDesktopInterop = compositor.cast()?;
    unsafe { interop.CreateDesktopWindowTarget(hwnd, false) }
}

fn draw(target: &DesktopWindowTarget, size: Vector2, radius: f32) -> Result<()> {
    let compositor = target.Compositor()?;
    // A window region alone leaves the system backdrop rectangular.
    let shape = compositor.CreateRoundedRectangleGeometry()?;
    shape.SetSize(size)?;
    shape.SetCornerRadius(Vector2 {
        X: radius,
        Y: radius,
    })?;
    let visual = compositor.CreateSpriteVisual()?;
    visual.SetSize(size)?;
    visual.SetClip(&compositor.CreateGeometricClipWithGeometry(&shape)?)?;
    visual.SetBrush(&compositor.CreateHostBackdropBrush()?)?;
    target.SetRoot(&visual)
}
