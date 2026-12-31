//! The files of an image, out of the archive that iogridd has fetched.
//!
//! The thread that unpacks has the new folder as its root ([`super::inside`]). So a link of the image that leads
//! to `/etc` leads to the `/etc` of the image, for this code as for the program later.

use std::collections::{HashMap, HashSet};
use std::fs::{self, File, Permissions};
use std::io::{self, BufRead, BufReader, Read, Seek, SeekFrom};
use std::os::unix::fs::{symlink, PermissionsExt};
use std::path::{Component, Path, PathBuf};

use nix::sys::stat::{makedev, mknod, Mode, SFlag};
use rustix::fs::{chownat, utimensat, AtFlags, Timespec, Timestamps, CWD};
use tar::{Archive, EntryType};

use crate::No;

/// What a layer says that a file of the layers below is not there any more.
const GONE: &str = ".wh.";
/// The same for all that lies in its folder.
const ALL_GONE: &str = ".wh..wh..opq";

/// Puts the layers into `to`, one over the other, the lowest first.
pub fn unpack(archive: &File, layers: &[String], to: &Path) -> Result<(), No> {
    let places = places(archive).map_err(|e| No::Here(format!("the archive: {e}")))?;
    for layer in layers {
        let place = places.get(layer.trim_start_matches("sha256:"));
        let (from, size) = *place.ok_or_else(|| No::Here("the archive lacks a part".into()))?;
        let part = archive.try_clone().and_then(|mut file| {
            file.seek(SeekFrom::Start(from))?;
            Ok(BufReader::with_capacity(1 << 20, file.take(size)))
        });
        one(part.map_err(whose)?, to).map_err(whose)?;
    }
    Ok(())
}

/// Where each part begins, and how long it is.
fn places(mut archive: &File) -> io::Result<HashMap<String, (u64, u64)>> {
    archive.rewind()?;
    let mut all = Archive::new(archive);
    let mut places = HashMap::new();
    for part in all.entries_with_seek()? {
        let part = part?;
        let name = part.path()?.file_name().map(|n| n.to_owned());
        if let Some(name) = name.and_then(|n| n.into_string().ok()) {
            places.insert(name, (part.raw_file_position(), part.size()));
        }
    }
    Ok(places)
}

/// The image is at fault when its bytes make no sense or have no room. Everything else that a disk can say is ours.
fn whose(e: io::Error) -> No {
    match e.raw_os_error() {
        None => {
            No::Image("a layer of it is damaged, or of a form that nobody else reads either".into())
        }
        Some(_) if e.kind() == io::ErrorKind::StorageFull => {
            No::Image("unpacked it is larger than an image of its size may be".into())
        }
        Some(_) => No::Here(format!("unpacking: {e}")),
    }
}

fn one(mut part: impl BufRead, to: &Path) -> io::Result<()> {
    let begins = part.fill_buf()?;
    if begins.starts_with(&[0x1f, 0x8b]) {
        files(flate2::bufread::MultiGzDecoder::new(part), to)
    } else if begins.starts_with(&[0x28, 0xb5, 0x2f, 0xfd]) {
        let open = ruzstd::decoding::StreamingDecoder::new(part);
        files(open.map_err(|e| io::Error::other(e.to_string()))?, to)
    } else {
        files(part, to)
    }
}

fn files(layer: impl Read, to: &Path) -> io::Result<()> {
    let root = nix::unistd::Uid::effective().is_root();
    // Of this layer. They stay when it says that its folder was emptied.
    let mut new = HashSet::new();
    let mut layer = Archive::new(layer);
    for entry in layer.entries()? {
        let mut entry = entry?;
        let Some(path) = inside(to, &entry.path()?)? else {
            continue;
        };
        let name = path.file_name().unwrap_or_default().to_string_lossy();
        let folder = path.parent().unwrap_or(to);
        if name == ALL_GONE {
            empty(folder, &new)?;
            continue;
        }
        if let Some(name) = name.strip_prefix(GONE) {
            remove(&folder.join(name))?;
            continue;
        }
        fs::create_dir_all(folder)?;
        let header = entry.header();
        let kind = header.entry_type();
        let mode = header.mode().unwrap_or(0) & 0o7777;
        let is_folder = |p: &Path| fs::symlink_metadata(p).is_ok_and(|m| m.is_dir());
        if !(kind.is_dir() && is_folder(&path)) {
            remove(&path)?;
        }
        let device = |header: &tar::Header| {
            let part = |n: io::Result<Option<u32>>| n.map(|n| u64::from(n.unwrap_or(0)));
            io::Result::Ok(makedev(
                part(header.device_major())?,
                part(header.device_minor())?,
            ))
        };
        let node = |kind, device| {
            io::Result::Ok(mknod(&path, kind, Mode::from_bits_truncate(mode), device)?)
        };
        match kind {
            EntryType::Directory => {
                if !is_folder(&path) {
                    fs::create_dir(&path)?;
                }
            }
            EntryType::Symlink => symlink(link(&entry)?, &path)?,
            EntryType::Link => {
                let old = inside(to, &link(&entry)?)?;
                fs::hard_link(old.ok_or(io::ErrorKind::InvalidData)?, &path)?;
            }
            EntryType::Fifo => node(SFlag::S_IFIFO, 0)?,
            EntryType::Char if root => node(SFlag::S_IFCHR, device(header)?)?,
            EntryType::Block if root => node(SFlag::S_IFBLK, device(header)?)?,
            EntryType::Regular | EntryType::Continuous | EntryType::GNUSparse => {
                io::copy(&mut entry, &mut File::create(&path)?)?;
            }
            _ => continue,
        }
        let header = entry.header();
        if root && kind != EntryType::Link {
            // Some tools leave a number out when it is 0.
            let number = |n: io::Result<u64>| n.ok().and_then(|n| n.try_into().ok()).unwrap_or(0);
            let owner = rustix::fs::Uid::from_raw(number(header.uid()));
            let group = rustix::fs::Gid::from_raw(number(header.gid()));
            let flags = AtFlags::SYMLINK_NOFOLLOW;
            chownat(CWD, &path, Some(owner), Some(group), flags)?;
        }
        if !matches!(kind, EntryType::Symlink | EntryType::Link) {
            // After the owner, for a change of him takes the rights "as its owner" away.
            fs::set_permissions(&path, Permissions::from_mode(mode))?;
        }
        if matches!(kind, EntryType::Regular | EntryType::Continuous) {
            // Python looks at the time of a file, and a web server tells it.
            let time = Timespec {
                tv_sec: i64::try_from(header.mtime().unwrap_or(0)).unwrap_or(0),
                tv_nsec: 0,
            };
            let times = Timestamps {
                last_access: time,
                last_modification: time,
            };
            utimensat(CWD, &path, &times, AtFlags::empty())?;
        }
        new.insert(path);
    }
    Ok(())
}

fn link(entry: &tar::Entry<impl Read>) -> io::Result<PathBuf> {
    let link = entry.link_name()?.ok_or(io::ErrorKind::InvalidData)?;
    Ok(link.into_owned())
}

/// The path of an entry under `to`; none for the folder itself.
fn inside(to: &Path, path: &Path) -> io::Result<Option<PathBuf>> {
    let mut whole = to.to_path_buf();
    let mut any = false;
    for part in path.components() {
        match part {
            Component::Normal(name) => {
                whole.push(name);
                any = true;
            }
            Component::ParentDir => return Err(io::ErrorKind::InvalidData.into()),
            _ => {}
        }
    }
    Ok(any.then_some(whole))
}

/// Takes away what the layers below have put into a folder.
fn empty(folder: &Path, new: &HashSet<PathBuf>) -> io::Result<()> {
    let all = match fs::read_dir(folder) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(()),
        all => all?,
    };
    for entry in all {
        let path = entry?.path();
        if !new.contains(&path) {
            remove(&path)?;
        } else if fs::symlink_metadata(&path)?.is_dir() {
            empty(&path, new)?;
        }
    }
    Ok(())
}

fn remove(path: &Path) -> io::Result<()> {
    let gone = match fs::symlink_metadata(path) {
        Ok(about) if about.is_dir() => fs::remove_dir_all(path),
        Ok(_) => fs::remove_file(path),
        Err(e) => Err(e),
    };
    match gone {
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
        // It lies under something that is no folder, so it is not there.
        Err(e) if e.kind() == io::ErrorKind::NotADirectory => Ok(()),
        gone => gone,
    }
}

#[cfg(test)]
mod tests {
    use std::io::Write;

    use super::*;

    fn add(tar: &mut tar::Builder<Vec<u8>>, kind: EntryType, name: &str, text: &str) {
        let mut head = tar::Header::new_gnu();
        head.set_entry_type(kind);
        head.set_mode(if kind.is_dir() { 0o755 } else { 0o640 });
        head.set_mtime(1_000_000_000);
        if kind.is_symlink() || kind.is_hard_link() {
            head.set_size(0);
            tar.append_link(&mut head, name, text).unwrap();
        } else {
            head.set_size(text.len() as u64);
            tar.append_data(&mut head, name, text.as_bytes()).unwrap();
        }
    }

    fn layer(files: &[(EntryType, &str, &str)]) -> Vec<u8> {
        let mut tar = tar::Builder::new(Vec::new());
        for (kind, name, text) in files {
            add(&mut tar, *kind, name, text);
        }
        tar.into_inner().unwrap()
    }

    fn gzip(bytes: &[u8]) -> Vec<u8> {
        let mut gzip = flate2::write::GzEncoder::new(Vec::new(), flate2::Compression::fast());
        gzip.write_all(bytes).unwrap();
        gzip.finish().unwrap()
    }

    fn zstd(bytes: &[u8]) -> Vec<u8> {
        ruzstd::encoding::compress_to_vec(bytes, ruzstd::encoding::CompressionLevel::Fastest)
    }

    /// As iogridd writes it: each part under its digest, and zeros after the end up to a full block of the disk.
    fn archive(parts: &[(&str, Vec<u8>)]) -> File {
        let mut tar = tar::Builder::new(Vec::new());
        for (name, bytes) in parts {
            let mut head = tar::Header::new_gnu();
            head.set_size(bytes.len() as u64);
            let name = format!("blobs/sha256/{name}");
            tar.append_data(&mut head, name, bytes.as_slice()).unwrap();
        }
        let mut file = tempfile::tempfile().unwrap();
        file.write_all(&tar.into_inner().unwrap()).unwrap();
        file.write_all(&[0; 4096]).unwrap();
        file
    }

    fn sum(names: &[&str]) -> Vec<String> {
        names.iter().map(|n| format!("sha256:{n}")).collect()
    }

    use EntryType::{Directory, Link, Regular, Symlink};

    #[test]
    fn layers_lie_one_over_the_other() {
        let low = layer(&[
            (Directory, "./", ""),
            (Directory, "etc/", ""),
            (Regular, "etc/old", "old"),
            (Regular, "etc/both", "low"),
            (Regular, "cache/a", "a"),
            (Regular, "cache/deep/b", "b"),
            (Regular, "bin/tool", "tool"),
            (Symlink, "bin/other", "/bin/tool"),
            (Link, "bin/same", "bin/tool"),
            (Directory, "turns", ""),
            (Regular, "turns/x", "x"),
        ]);
        let high = layer(&[
            (Regular, "etc/both", "high"),
            (Regular, "etc/.wh.old", ""),
            (Regular, "cache/new", "new"),
            (Regular, "cache/.wh..wh..opq", ""),
            (Regular, "turns", "now a file"),
            (Regular, "bin/.wh.never-was", ""),
        ]);
        let folder = tempfile::tempdir().unwrap();
        let (to, read) = (folder.path(), |name: &str| {
            fs::read_to_string(folder.path().join(name)).ok()
        });
        let file = archive(&[("aa", gzip(&low)), ("bb", zstd(&high)), ("cc", vec![0; 9])]);
        unpack(&file, &sum(&["aa", "bb"]), to).unwrap();
        assert_eq!(read("etc/both").as_deref(), Some("high"));
        assert_eq!(read("etc/old"), None);
        assert_eq!(read("cache/new").as_deref(), Some("new"));
        assert!(!to.join("cache/a").exists() && !to.join("cache/deep").exists());
        assert_eq!(read("turns").as_deref(), Some("now a file"));
        assert_eq!(read("bin/same").as_deref(), Some("tool"));
        let other = fs::read_link(to.join("bin/other")).unwrap();
        assert_eq!(other, Path::new("/bin/tool"));
        let about = fs::metadata(to.join("etc/both")).unwrap();
        assert_eq!(about.permissions().mode() & 0o7777, 0o640);
        assert_eq!(
            about.modified().unwrap(),
            std::time::UNIX_EPOCH + std::time::Duration::from_secs(1_000_000_000)
        );
        // The same layer can stand twice in an image.
        unpack(&file, &sum(&["aa", "bb", "aa"]), to).unwrap();
        assert_eq!(read("etc/both").as_deref(), Some("low"));
    }

    #[test]
    fn it_is_said_who_is_at_fault() {
        let folder = tempfile::tempdir().unwrap();
        let mut torn = gzip(&layer(&[(
            Regular,
            "a",
            "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        )]));
        torn.truncate(torn.len() / 2);
        // A layer by its bytes, but one that wants to leave the folder.
        let mut leaves = layer(&[(Regular, "xx/a", "a")]);
        leaves[..2].copy_from_slice(b"..");
        let mut head = tar::Header::from_byte_slice(&leaves[..512]).clone();
        head.set_cksum();
        leaves[..512].copy_from_slice(head.as_bytes());
        let file = archive(&[
            ("aa", torn),
            ("bb", b"no archive at all".repeat(50)),
            ("cc", leaves),
        ]);
        for bad in ["aa", "bb", "cc"] {
            let no = unpack(&file, &sum(&[bad]), folder.path());
            assert!(matches!(no, Err(No::Image(_))), "{bad}: {no:?}");
        }
        let no = unpack(&file, &sum(&["dd"]), folder.path());
        assert!(matches!(no, Err(No::Here(_))), "{no:?}");
        assert!(!folder.path().parent().unwrap().join("a").exists());
    }
}
