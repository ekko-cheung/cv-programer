use std::io;

use windows_sys::Win32::{
    Foundation::{CloseHandle, ERROR_ALREADY_EXISTS, GetLastError, HANDLE},
    System::Threading::CreateMutexW,
};

pub struct Instance(HANDLE);

pub fn acquire() -> io::Result<Option<Instance>> {
    acquire_named("Local\\com.cvprogramer.app.single-instance")
}

fn acquire_named(name: &str) -> io::Result<Option<Instance>> {
    let name: Vec<u16> = name.encode_utf16().chain(Some(0)).collect();
    // The handle keeps the named mutex alive for the lifetime of the application.
    let handle = unsafe { CreateMutexW(std::ptr::null(), 0, name.as_ptr()) };
    if handle.is_null() {
        return Err(io::Error::last_os_error());
    }
    let exists = unsafe { GetLastError() } == ERROR_ALREADY_EXISTS;
    if exists {
        unsafe { CloseHandle(handle) };
        Ok(None)
    } else {
        Ok(Some(Instance(handle)))
    }
}

impl Drop for Instance {
    fn drop(&mut self) {
        unsafe { CloseHandle(self.0) };
    }
}

#[cfg(test)]
mod tests {
    use super::acquire_named;

    #[test]
    fn prevents_a_second_instance_and_releases_on_exit() {
        let name = format!("Local\\cv-programer-test-{}", std::process::id());
        let first = acquire_named(&name).unwrap().unwrap();
        assert!(acquire_named(&name).unwrap().is_none());
        drop(first);
        assert!(acquire_named(&name).unwrap().is_some());
    }
}
