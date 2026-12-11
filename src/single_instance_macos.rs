use std::{
    fs::{self, File, OpenOptions, TryLockError},
    io,
    path::Path,
};

pub fn acquire(directory: &Path) -> io::Result<Option<File>> {
    fs::create_dir_all(directory)?;
    let file = OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(false)
        .open(directory.join("instance.lock"))?;
    match file.try_lock() {
        Ok(()) => Ok(Some(file)),
        Err(TryLockError::WouldBlock) => Ok(None),
        Err(TryLockError::Error(error)) => Err(error),
    }
}

#[cfg(test)]
mod tests {
    use super::acquire;

    #[test]
    fn prevents_a_second_instance_and_releases_on_exit() {
        let directory =
            std::env::temp_dir().join(format!("cv-programer-instance-test-{}", std::process::id()));
        let first = acquire(&directory).unwrap().unwrap();
        assert!(acquire(&directory).unwrap().is_none());
        drop(first);
        let second = acquire(&directory).unwrap().unwrap();
        drop(second);
        std::fs::remove_file(directory.join("instance.lock")).unwrap();
        std::fs::remove_dir(directory).unwrap();
    }
}
