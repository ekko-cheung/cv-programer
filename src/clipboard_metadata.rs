#[cfg(target_os = "macos")]
pub fn source_app() -> Option<String> {
    use objc2_app_kit::NSWorkspace;

    // When the pasteboard has no owner information, use the app receiving input.
    objc2::rc::autoreleasepool(|_| {
        let app = NSWorkspace::sharedWorkspace().frontmostApplication()?;
        Some(app.localizedName()?.to_string())
    })
}

#[cfg(target_os = "windows")]
pub fn source_app() -> Option<String> {
    use std::path::Path;
    use windows_sys::Win32::{
        Foundation::CloseHandle,
        System::{
            DataExchange::GetClipboardOwner,
            Threading::{
                OpenProcess, PROCESS_NAME_WIN32, PROCESS_QUERY_LIMITED_INFORMATION,
                QueryFullProcessImageNameW,
            },
        },
        UI::WindowsAndMessaging::{GetForegroundWindow, GetWindowThreadProcessId},
    };

    // Some clipboard writers don't supply an owner window.
    let owner = unsafe { GetClipboardOwner() };
    let window = if owner.is_null() {
        unsafe { GetForegroundWindow() }
    } else {
        owner
    };
    if window.is_null() {
        return None;
    }

    let mut pid = 0;
    unsafe { GetWindowThreadProcessId(window, &mut pid) };
    let process = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid) };
    if process.is_null() {
        return None;
    }

    let mut path = vec![0u16; 32_768];
    let mut len = path.len() as u32;
    let found = unsafe {
        let found =
            QueryFullProcessImageNameW(process, PROCESS_NAME_WIN32, path.as_mut_ptr(), &mut len);
        CloseHandle(process);
        found
    };
    if found == 0 {
        return None;
    }
    let path = String::from_utf16_lossy(&path[..len as usize]);
    Some(Path::new(&path).file_stem()?.to_string_lossy().into_owned())
}

#[cfg(target_os = "macos")]
pub fn sequence() -> Option<u64> {
    use objc2_app_kit::NSPasteboard;
    Some(objc2::rc::autoreleasepool(|_| {
        NSPasteboard::generalPasteboard().changeCount() as u64
    }))
}

#[cfg(target_os = "windows")]
pub fn sequence() -> Option<u64> {
    use windows_sys::Win32::System::DataExchange::GetClipboardSequenceNumber;
    let sequence = unsafe { GetClipboardSequenceNumber() };
    (sequence != 0).then_some(u64::from(sequence))
}

#[cfg(not(any(target_os = "macos", target_os = "windows")))]
pub fn source_app() -> Option<String> {
    None
}

#[cfg(not(any(target_os = "macos", target_os = "windows")))]
pub fn sequence() -> Option<u64> {
    None
}
