//! Whose folders are, for the uninstall. Root deletes only where nobody else can put a link or
//! another folder on the way. Elsewhere the account does it that can: it reaches what it may
//! delete anyway, and nothing more.

use std::io::{Error, ErrorKind, Result};
use std::os::unix::fs::MetadataExt;
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

/// Number of the owner and of the group, and whether others may change it too.
type Owner = (u32, u32, bool);

/// A link counts itself, not where it leads, and it has no rights of its own. In a folder like
/// `/tmp` nobody can move what belongs to somebody else.
fn owner_of(path: &Path) -> Option<Owner> {
    let it = std::fs::symlink_metadata(path).ok()?;
    let others = !it.is_symlink() && it.mode() & 0o022 != 0 && it.mode() & 0o1000 == 0;
    Some((it.uid(), it.gid(), others))
}

fn my_number() -> Result<u32> {
    Ok(std::fs::metadata("/proc/self")?.uid())
}

/// All folders above this one and itself, from the top, also where each link on the way leads.
fn way_to(folder: &Path) -> Vec<PathBuf> {
    let above = folder.parent();
    let mut way = above.map(way_to).unwrap_or_default();
    way.push(folder.to_owned());
    // At the end of one that leads to nothing yet somebody can still make something. One that
    // leads in a circle has no end, and the system says so with another error.
    let ends = |e: Error| e.kind() == ErrorKind::NotFound;
    if folder.is_symlink() && folder.metadata().map_or_else(ends, |_| true) {
        if let (Some(above), Ok(to)) = (above, folder.read_link()) {
            way.extend(way_to(&above.join(to)));
        }
    }
    way
}

/// The first account from the top, other than root, that can put something else in the place
/// of `path`. An error: more than one can.
fn who_else(path: &Path, owner_of: fn(&Path) -> Option<Owner>) -> Result<Option<(u32, u32)>> {
    for place in path.parent().map(way_to).unwrap_or_default() {
        match owner_of(&place) {
            Some((uid, gid, _)) if uid != 0 => return Ok(Some((uid, gid))),
            Some((_, _, true)) => {
                return Err(Error::other(format!(
                    "others than root can change {}, so root removes nothing there",
                    place.display()
                )))
            }
            _ => {}
        }
    }
    Ok(None)
}

/// Whether this account may believe what the file says: for root, whether only root can put
/// one there.
pub fn is_mine_alone(file: &Path) -> bool {
    my_number().is_ok_and(|me| me != 0) || matches!(who_else(file, owner_of), Ok(None))
}

/// Delete a folder with all that is in it. A link goes, and what it leads to stays.
pub fn remove_folder(folder: &Path) -> Result<()> {
    remove_as(folder, my_number()?, owner_of).map_err(|e| {
        if e.kind() != ErrorKind::PermissionDenied {
            return e;
        }
        Error::other(format!(
            "{e}. Something in it belongs to another account. To delete it: sudo rm -r '{}'",
            folder.display()
        ))
    })
}

fn remove_as(folder: &Path, me: u32, owner_of: fn(&Path) -> Option<Owner>) -> Result<()> {
    let folder = std::path::absolute(folder)?;
    let account = if me == 0 {
        who_else(&folder, owner_of)?
    } else {
        None
    };
    let Some((uid, gid)) = account else {
        return std::fs::remove_dir_all(folder);
    };
    let mut rm = Command::new("rm");
    rm.args(["-rf", "--"]).arg(folder).current_dir("/");
    let done = rm.stdin(Stdio::null()).uid(uid).gid(gid).output()?;
    if done.status.success() {
        return Ok(());
    }
    let why = String::from_utf8_lossy(&done.stderr);
    Err(Error::other(why.trim().to_string()))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{symlink, PermissionsExt};

    /// In a test the name of a folder says whose it is: `mine` belongs to whoever runs this,
    /// `theirs` to another account, `open` to root and others can change it. All else is root's.
    fn by_name(path: &Path) -> Option<Owner> {
        let it = path.symlink_metadata().ok()?;
        Some(match path.file_name()?.to_str()? {
            "mine" => (it.uid(), it.gid(), false),
            "theirs" => (it.uid() + 1, it.gid() + 1, false),
            "open" => (0, 0, true),
            _ => (0, 0, false),
        })
    }

    #[test]
    fn a_folder_goes_in_the_account_that_can_change_the_way_to_it() {
        let dir = tempfile::tempdir().unwrap();
        let put = |name: &str| {
            let folder = dir.path().join(name);
            std::fs::create_dir_all(folder.join("run")).unwrap();
            std::fs::write(folder.join("key.pem"), "").unwrap();
            folder
        };
        let who = |folder: &Path| who_else(folder, by_name).map_err(|e| e.to_string());
        let me = my_number().unwrap();
        // Of root, and the folder itself of the service: only the way to it counts.
        for name in ["roots/state", "roots/theirs"] {
            assert_eq!(who(&put(name)), Ok(None));
        }
        assert_eq!(who(&put("mine/state")).unwrap().unwrap().0, me);
        // The first from the top can change all below it.
        assert_eq!(who(&put("theirs/mine/state")).unwrap().unwrap().0, me + 1);
        assert!(who(&put("open/state"))
            .unwrap_err()
            .contains("others than root can change"));
        // By a link on the way, also one that leads back to root.
        symlink(dir.path().join("mine"), dir.path().join("roots/link")).unwrap();
        symlink(dir.path().join("roots"), dir.path().join("mine/back")).unwrap();
        for name in [
            "roots/link/state",
            "mine/back/state",
            "roots/link/back/state",
        ] {
            let found = who(&dir.path().join(name)).unwrap();
            assert_eq!(found.unwrap().0, me, "{name}");
        }

        // By one whose end is not there yet: whoever can make it has the way.
        let at = |name: &str| dir.path().join(name);
        symlink(at("mine/later"), at("roots/to-later")).unwrap();
        symlink(at("roots/later"), at("roots/to-nothing")).unwrap();
        symlink(at("mine/circle"), at("mine/round")).unwrap();
        symlink(at("mine/round"), at("mine/circle")).unwrap();
        assert_eq!(who(&at("roots/to-later/state")).unwrap().unwrap().0, me);
        assert_eq!(who(&at("roots/to-nothing/state")), Ok(None));
        assert_eq!(who(&at("mine/circle/state")).unwrap().unwrap().0, me);

        for name in ["roots/state", "mine/state"] {
            let folder = put(name);
            remove_as(&folder, 0, by_name).unwrap();
            assert!(!folder.exists(), "{name}");
        }
        // Only root becomes somebody else.
        let theirs = put("theirs/state");
        if me != 0 {
            assert!(remove_as(&theirs, 0, by_name).is_err());
            assert!(theirs.join("key.pem").exists());
        }
        remove_as(&theirs, 501, by_name).unwrap();
        assert!(!theirs.exists());
        assert!(remove_as(&put("open/state"), 0, by_name).is_err());
        assert!(dir.path().join("open/state/key.pem").exists());
    }

    #[test]
    fn whoever_may_not_delete_a_folder_hears_who_may() {
        let dir = tempfile::tempdir().unwrap();
        let folder = dir.path().join(".iogrid");
        std::fs::create_dir_all(folder.join("run/of-root")).unwrap();
        let rights = |mode| {
            let mode = std::fs::Permissions::from_mode(mode);
            std::fs::set_permissions(folder.join("run"), mode).unwrap();
        };
        // To the person a folder of root is one in which he cannot write.
        rights(0o555);
        let done = remove_folder(&folder);
        // For root there are no such rights.
        if my_number().unwrap() == 0 {
            return;
        }
        let why = done.unwrap_err().to_string();
        let command = format!("sudo rm -r '{}'", folder.display());
        assert!(why.ends_with(&command), "{why}");
        rights(0o755);
        remove_folder(&folder).unwrap();
        assert!(!folder.exists());
    }

    #[test]
    fn what_a_link_leads_to_stays() {
        let dir = tempfile::tempdir().unwrap();
        for above in ["mine", "roots"] {
            let kept = dir.path().join(above).join("kept");
            std::fs::create_dir_all(&kept).unwrap();
            let link = dir.path().join(above).join("state");
            symlink(&kept, &link).unwrap();
            remove_as(&link, 0, by_name).unwrap();
            assert!(kept.exists() && !link.is_symlink(), "{above}");
        }
    }

    #[test]
    fn what_it_really_asks() {
        let dir = tempfile::tempdir().unwrap();
        let folder = dir.path().join("x");
        std::fs::create_dir(&folder).unwrap();
        for (mode, others) in [
            (0o755, false),
            (0o775, true),
            (0o757, true),
            (0o1777, false),
        ] {
            let mode = std::fs::Permissions::from_mode(mode);
            std::fs::set_permissions(&folder, mode).unwrap();
            assert_eq!(owner_of(&folder).unwrap().2, others);
        }
        symlink(&folder, dir.path().join("link")).unwrap();
        assert!(!owner_of(&dir.path().join("link")).unwrap().2);
        assert_eq!(who_else(Path::new("/etc/passwd"), owner_of).unwrap(), None);
    }
}
