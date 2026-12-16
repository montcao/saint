//! Private persistence for the transition planner; no runtime effects occur here.
use crate::lifecycle::{Command, Event, Lifecycle};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::ffi::CStr;
use std::fs::{File, OpenOptions};
use std::io::{self, Read, Write};
use std::os::fd::{AsRawFd, FromRawFd};
use std::os::unix::fs::{MetadataExt, OpenOptionsExt};
use std::path::Path;

const MAX_BYTES: u64 = 1024 * 1024;
const MAX_EVENTS: usize = 4096;

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Record {
    version: u32,
    events: Vec<Event>,
    checksum: String,
}

/// The caller must register this directory outside all guest mounts, beneath
/// trusted ancestors. Same-user host processes remain trusted. The stable lock
/// inode is never replaced or removed by this library. This is not a VM runner.
pub struct Journal {
    _lock: File,
    directory: File,
    events: Vec<Event>,
    state: Lifecycle,
    poisoned: bool,
    #[cfg(test)]
    fail_at: Option<u8>,
}

fn invalid() -> io::Error {
    io::Error::new(io::ErrorKind::InvalidData, "invalid lifecycle journal")
}
fn private(file: &File, directory: bool) -> io::Result<()> {
    let m = file.metadata()?;
    // SAFETY: geteuid has no arguments or memory preconditions.
    let uid = unsafe { libc::geteuid() };
    if m.uid() != uid
        || m.mode() & 0o077 != 0
        || (directory && !m.is_dir())
        || (!directory && (!m.is_file() || m.nlink() != 1))
    {
        return Err(invalid());
    }
    Ok(())
}
fn open_at(dir: &File, name: &CStr, flags: i32) -> io::Result<File> {
    // SAFETY: dir is live and name is NUL terminated. Returned fd is uniquely owned.
    let fd = unsafe {
        libc::openat(
            dir.as_raw_fd(),
            name.as_ptr(),
            flags | libc::O_CLOEXEC | libc::O_NOFOLLOW | libc::O_NONBLOCK,
            0o600,
        )
    };
    if fd < 0 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: successful openat yielded a new owned fd.
    let file = unsafe { File::from_raw_fd(fd) };
    private(&file, false)?;
    Ok(file)
}
fn checksum(events: &[Event]) -> io::Result<String> {
    let bytes = serde_json::to_vec(&(1u32, events)).map_err(|_| invalid())?;
    Ok(format!("{:x}", Sha256::digest(bytes)))
}
impl Journal {
    pub fn open(root: &Path) -> io::Result<Self> {
        let directory = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW | libc::O_DIRECTORY | libc::O_CLOEXEC)
            .open(root)?;
        private(&directory, true)?;
        let mut new_lock = false;
        let lock = match open_at(
            &directory,
            c"lock",
            libc::O_RDWR | libc::O_CREAT | libc::O_EXCL,
        ) {
            Ok(file) => {
                new_lock = true;
                file.sync_all()?;
                directory.sync_all()?;
                file
            }
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists => {
                open_at(&directory, c"lock", libc::O_RDWR)?
            }
            Err(e) => return Err(e),
        };
        lock.try_lock().map_err(|_| {
            io::Error::new(
                io::ErrorKind::WouldBlock,
                "journal controller already active",
            )
        })?;
        // A partial transaction never becomes permission to retry a runtime effect.
        match open_at(&directory, c"journal.pending", libc::O_RDONLY) {
            Err(e) if e.kind() == io::ErrorKind::NotFound => {}
            _ => return Err(invalid()),
        }
        let events = match open_at(&directory, c"journal.json", libc::O_RDONLY) {
            Ok(file) => {
                if file.metadata()?.len() > MAX_BYTES {
                    return Err(invalid());
                }
                let mut bytes = Vec::new();
                file.take(MAX_BYTES + 1).read_to_end(&mut bytes)?;
                if bytes.len() as u64 > MAX_BYTES {
                    return Err(invalid());
                }
                let record: Record = serde_json::from_slice(&bytes).map_err(|_| invalid())?;
                if record.version != 1
                    || record.events.len() > MAX_EVENTS
                    || checksum(&record.events)? != record.checksum
                {
                    return Err(invalid());
                }
                record.events
            }
            Err(e) if e.kind() == io::ErrorKind::NotFound && new_lock => Vec::new(),
            Err(e) => return Err(e),
        };
        let mut state = Lifecycle::new();
        for event in &events {
            state = state.apply(*event).map_err(|_| invalid())?.state;
        }
        let mut journal = Self {
            _lock: lock,
            directory,
            events,
            state,
            poisoned: false,
            #[cfg(test)]
            fail_at: None,
        };
        if new_lock {
            journal.apply(Event::Reconcile)?;
        }
        Ok(journal)
    }
    pub fn state(&self) -> &Lifecycle {
        &self.state
    }
    fn checkpoint(&self, _stage: u8) -> io::Result<()> {
        #[cfg(test)]
        if self.fail_at == Some(_stage) {
            return Err(io::Error::from_raw_os_error(libc::ENOSPC));
        }
        Ok(())
    }
    /// A command is returned only after intent is synchronized. After an I/O
    /// error this controller cannot issue further commands; reopen/reconcile.
    pub fn apply(&mut self, event: Event) -> io::Result<Option<Command>> {
        if self.poisoned || self.events.len() >= MAX_EVENTS {
            return Err(invalid());
        }
        let transition = self.state.apply(event).map_err(|_| invalid())?;
        let mut events = self.events.clone();
        events.push(event);
        let bytes = serde_json::to_vec(&Record {
            version: 1,
            checksum: checksum(&events)?,
            events: events.clone(),
        })
        .map_err(|_| invalid())?;
        if bytes.len() as u64 > MAX_BYTES {
            return Err(invalid());
        }
        self.poisoned = true;
        self.checkpoint(0)?;
        let mut file = open_at(
            &self.directory,
            c"journal.pending",
            libc::O_WRONLY | libc::O_CREAT | libc::O_EXCL,
        )?;
        self.checkpoint(1)?;
        file.write_all(&bytes)?;
        self.checkpoint(2)?;
        file.sync_all()?;
        self.checkpoint(3)?;
        // SAFETY: both names are fixed and both directory descriptors are live.
        if unsafe {
            libc::renameat(
                self.directory.as_raw_fd(),
                c"journal.pending".as_ptr(),
                self.directory.as_raw_fd(),
                c"journal.json".as_ptr(),
            )
        } != 0
        {
            return Err(io::Error::last_os_error());
        }
        self.checkpoint(4)?;
        self.directory.sync_all()?;
        self.events = events;
        self.state = transition.state;
        self.poisoned = false;
        Ok(transition.command)
    }
}
#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::{fs, path::PathBuf};
    static NEXT: AtomicU64 = AtomicU64::new(0);
    struct Temp(PathBuf);
    impl Temp {
        fn new() -> Self {
            let path = std::env::temp_dir().join(format!(
                "saint-journal-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            ));
            fs::create_dir(&path).unwrap();
            fs::set_permissions(&path, fs::Permissions::from_mode(0o700)).unwrap();
            Self(path)
        }
    }
    impl Drop for Temp {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }
    #[test]
    fn durable_intent_and_cancel_survive_reopen() {
        let root = Temp::new();
        let mut j = Journal::open(&root.0).unwrap();
        assert!(j.apply(Event::Create).unwrap().is_some());
        j.apply(Event::Cancel).unwrap();
        drop(j);
        let mut restored = Journal::open(&root.0).unwrap();
        assert!(restored.state().cancelled());
        assert!(restored.state().reservation_held());
        assert!(restored.apply(Event::Create).is_err());
    }
    #[test]
    fn controller_exclusion_and_release() {
        let root = Temp::new();
        let j = Journal::open(&root.0).unwrap();
        assert!(Journal::open(&root.0).is_err());
        drop(j);
        assert!(Journal::open(&root.0).is_ok());
    }
    #[test]
    fn corrupt_or_interrupted_journal_is_not_empty_state() {
        for bytes in [
            b"{".as_slice(),
            br#"{"version":2,"events":[]}"#,
            br#"{"version":1,"events":["Start"]}"#,
        ] {
            let root = Temp::new();
            fs::write(root.0.join("journal.json"), bytes).unwrap();
            fs::set_permissions(
                root.0.join("journal.json"),
                fs::Permissions::from_mode(0o600),
            )
            .unwrap();
            assert!(Journal::open(&root.0).is_err());
        }
        let root = Temp::new();
        fs::write(root.0.join("journal.pending"), b"partial").unwrap();
        assert!(Journal::open(&root.0).is_err());
    }
    #[test]
    fn failed_write_never_releases_command() {
        let root = Temp::new();
        let mut j = Journal::open(&root.0).unwrap();
        fs::create_dir(root.0.join("journal.pending")).unwrap();
        assert!(j.apply(Event::Create).is_err());
        assert_eq!(j.state().revision(), 0);
        fs::remove_dir(root.0.join("journal.pending")).unwrap();
        assert!(j.apply(Event::Create).is_err());
    }
    #[test]
    fn child_lock_probe() {
        if let Some(path) = std::env::var_os("SAINT_JOURNAL_LOCK_TEST") {
            assert!(Journal::open(Path::new(&path)).is_err());
        }
    }
    #[test]
    fn other_process_cannot_control_locked_journal() {
        let root = Temp::new();
        let _journal = Journal::open(&root.0).unwrap();
        let status = std::process::Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "journal::tests::child_lock_probe"])
            .env("SAINT_JOURNAL_LOCK_TEST", &root.0)
            .status()
            .unwrap();
        assert!(status.success());
    }
    #[test]
    fn every_write_failure_withholds_command_and_preserves_uncertainty() {
        for stage in 0..=4 {
            let root = Temp::new();
            let mut j = Journal::open(&root.0).unwrap();
            j.fail_at = Some(stage);
            assert_eq!(
                j.apply(Event::Create).unwrap_err().raw_os_error(),
                Some(libc::ENOSPC)
            );
            assert!(j.apply(Event::Create).is_err());
            drop(j);
            let restored = Journal::open(&root.0);
            if stage == 0 {
                assert_eq!(restored.unwrap().state().revision(), 0);
            } else if stage < 4 {
                assert!(restored.is_err());
            } else {
                let mut restored = restored.unwrap();
                assert!(restored.state().reservation_held());
                assert!(restored.apply(Event::Create).is_err());
            }
        }
    }
    #[test]
    fn directory_replacement_cannot_redirect_writes() {
        let root = Temp::new();
        let mut j = Journal::open(&root.0).unwrap();
        let moved = root.0.with_extension("moved");
        fs::rename(&root.0, &moved).unwrap();
        fs::create_dir(&root.0).unwrap();
        j.apply(Event::Create).unwrap();
        assert!(!root.0.join("journal.json").exists());
        assert!(moved.join("journal.json").exists());
        fs::remove_dir_all(moved).unwrap();
    }
    #[test]
    fn valid_checksum_does_not_authorize_invalid_history() {
        let root = Temp::new();
        let events = vec![Event::Start];
        let record = Record {
            version: 1,
            checksum: checksum(&events).unwrap(),
            events,
        };
        let path = root.0.join("journal.json");
        fs::write(&path, serde_json::to_vec(&record).unwrap()).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        assert!(Journal::open(&root.0).is_err());
    }
    #[test]
    fn symlink_special_and_shared_state_are_refused() {
        use std::os::unix::fs::symlink;
        let root = Temp::new();
        symlink("missing", root.0.join("lock")).unwrap();
        assert!(Journal::open(&root.0).is_err());
        fs::remove_file(root.0.join("lock")).unwrap();
        fs::set_permissions(&root.0, fs::Permissions::from_mode(0o755)).unwrap();
        assert!(Journal::open(&root.0).is_err());
    }
    #[test]
    fn lost_or_modified_established_state_fails_closed() {
        let root = Temp::new();
        let mut j = Journal::open(&root.0).unwrap();
        j.apply(Event::Create).unwrap();
        drop(j);
        let path = root.0.join("journal.json");
        let bytes = fs::read(&path).unwrap();
        let mut record: Record = serde_json::from_slice(&bytes).unwrap();
        record.events.push(Event::Cancel);
        fs::write(&path, serde_json::to_vec(&record).unwrap()).unwrap();
        assert!(Journal::open(&root.0).is_err());
        fs::remove_file(&path).unwrap();
        assert!(Journal::open(&root.0).is_err());
    }
}
