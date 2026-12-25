//! The scripts of a build and the patterns of its results. Everything here is
//! text in, text out; [`crate::place`] runs it.

use std::collections::{BTreeMap, BTreeSet, HashSet};

use crate::platform::Platform;
use crate::Secrets;

/// The customer's archive, as long as it is not unpacked.
pub(crate) const SOURCE: &str = "source.tar.gz";
/// The result that is on its way to the service.
pub(crate) const RESULT: &str = "result";
/// Exit code of [`unpack`] when the archive did not come through whole.
pub(crate) const DAMAGED: i32 = 66;
/// More results a build cannot have.
pub(crate) const MAX_RESULTS: usize = 50;
const MAX_NAME: usize = 128;
/// More files are not looked at, and no path is longer. The list comes out of the
/// build's place, so it can hold anything.
const MAX_LISTED: usize = 1_000_000;
const MAX_PATH: usize = 4096;

/// These three go into a keychain; all other secrets are exported.
const CERTIFICATE: &str = "IOS_CERTIFICATE_P12";
const CERTIFICATE_PASSWORD: &str = "IOS_CERTIFICATE_PASSWORD";
const PROFILE: &str = "IOS_PROVISIONING_PROFILE";

/// Make one word for the shell out of `s`.
pub(crate) fn sh_quote(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\\''"))
}

/// Name servers for the VM. The one it gets by itself is this Mac, and the VM
/// may not reach this Mac.
pub(crate) fn name_servers() -> &'static str {
    r#"set -euo pipefail
networksetup -listallnetworkservices | tail -n +2 | sed 's/^\*//' |
while IFS= read -r service; do
  sudo -n networksetup -setdnsservers "$service" 1.1.1.1 9.9.9.9
done"#
}

/// Clone a public repository into `repo`. Without any login: neither a stored
/// one nor a question for one, and no other protocol through a redirect.
pub(crate) fn clone(repo_url: &str, git_ref: &str) -> Result<String, String> {
    let lower = repo_url.to_ascii_lowercase();
    let host = lower.strip_prefix("https://").unwrap_or_default();
    let host = host.split('/').next().unwrap_or_default();
    if host.is_empty() || host.contains('@') {
        return Err("the address of the repository must be https:// without a login".into());
    }
    if git_ref.starts_with('-') {
        return Err(format!("{git_ref:?} is no branch, tag or commit"));
    }
    let git_ref = if git_ref.is_empty() { "HEAD" } else { git_ref };
    Ok(format!(
        "export GIT_TERMINAL_PROMPT=0 GIT_ASKPASS=/usr/bin/false GIT_ALLOW_PROTOCOL=https \
         GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=credential.helper GIT_CONFIG_VALUE_0=\n\
         attempt=1\n\
         until ( {fragment} ); do\n\
           if [ \"$attempt\" -ge 3 ]; then exit 1; fi\n\
           attempt=$((attempt + 1)); sleep 5\n\
         done",
        fragment = git_clone_checkout_fragment(repo_url, git_ref),
    ))
}

/// # Why `FETCH_HEAD` and not `git checkout <ref>` (#836)
///
/// The shallow `git clone --depth 50` only holds the repository's *default*
/// branch, and a shallow `git fetch origin <ref>` sets `FETCH_HEAD` WITHOUT
/// creating an `origin/<ref>` remote-tracking ref. So `git checkout <ref>`
/// fails ("pathspec did not match") for any NON-default branch. `FETCH_HEAD`
/// is set by the fetch and is right for both.
fn git_clone_checkout_fragment(repo_url: &str, git_ref: &str) -> String {
    format!(
        "if [ ! -d repo ]; then git clone --depth 50 {repo} repo; fi; \
         cd repo && git fetch origin {gref} && git checkout FETCH_HEAD",
        repo = sh_quote(repo_url),
        gref = sh_quote(git_ref),
    )
}

/// Ask which commit [`clone`] has checked out.
pub(crate) const COMMIT: &str = "git -C repo rev-parse --verify HEAD";

/// The answer to [`COMMIT`].
pub(crate) fn commit(line: &[u8]) -> Option<String> {
    let line = std::str::from_utf8(line).ok()?;
    let is_one = matches!(line.len(), 40 | 64)
        && line.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'));
    is_one.then(|| line.to_string())
}

/// Check the customer's archive and unpack it into `repo`.
pub(crate) fn unpack(platform: Platform, sha256: &str) -> String {
    format!(
        "set -euo pipefail\n\
         sum=\"$({sum} < {SOURCE})\"\n\
         if [ \"${{sum%% *}}\" != {sha256} ]; then exit {DAMAGED}; fi\n\
         mkdir repo\n\
         tar -xzf {SOURCE} -C repo\n\
         rm -f {SOURCE}",
        sum = platform.sha256(),
        sha256 = sh_quote(&sha256.to_ascii_lowercase()),
    )
}

/// Put the customer's certificate and profile into a new keychain of the VM.
/// `None`: the build has none.
pub(crate) fn signing(secrets: &Secrets) -> Option<String> {
    let value = |name| secrets.get(name).map_or("", |v| v.trim());
    let (certificate, profile) = (value(CERTIFICATE), value(PROFILE));
    if certificate.is_empty() && profile.is_empty() {
        return None;
    }
    let mut script = String::from("set -euo pipefail\n");
    if !certificate.is_empty() {
        script += &format!(
            r#"keychain="$HOME/Library/Keychains/iogrid-build.keychain-db"
pass="$(uuidgen)"
printf '%s' {certificate} | base64 --decode > certificate.p12
security create-keychain -p "$pass" "$keychain"
security set-keychain-settings -lut 21600 "$keychain"
security unlock-keychain -p "$pass" "$keychain"
security import certificate.p12 -P {password} -A -t cert -f pkcs12 -k "$keychain"
rm -f certificate.p12
security set-key-partition-list -S apple-tool:,apple: -s -k "$pass" "$keychain" > /dev/null
security list-keychains -d user -s "$keychain" login.keychain-db
"#,
            certificate = sh_quote(certificate),
            password = sh_quote(value(CERTIFICATE_PASSWORD)),
        );
    }
    if !profile.is_empty() {
        // Xcode 16 and newer look in the second folder.
        script += &format!(
            r#"printf '%s' {profile} | base64 --decode > profile
security cms -D -i profile > profile.plist
id="$(plutil -extract UUID raw -o - profile.plist)"
for folder in "$HOME/Library/MobileDevice/Provisioning Profiles" \
  "$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"; do
  mkdir -p "$folder"
  cp profile "$folder/$id.mobileprovision"
done
rm -f profile profile.plist
"#,
            profile = sh_quote(profile),
        );
    }
    Some(script)
}

/// The Xcode of this Mac that the customer asked for, else the one that is
/// selected, and the Node that React Native needs.
pub(crate) fn own_xcode(version: &str) -> String {
    let known = !version.is_empty() && version.bytes().all(|b| b.is_ascii_digit() || b == b'.');
    let version = if known { version } else { "26.5" };
    format!(
        "for app in /Applications/Xcode[-_]{version}.app /Applications/Xcode[-_]{version}.*.app; do\n\
           if [ -d \"$app/Contents/Developer\" ]; then\n\
             export DEVELOPER_DIR=\"$app/Contents/Developer\"; break\n\
           fi\n\
         done\n\
         if [ -d /opt/homebrew/opt/node@22/bin ]; then\n\
           export PATH=/opt/homebrew/opt/node@22/bin:$PATH\n\
         fi\n"
    )
}

/// The customer's command in the project folder, with the settings and secrets.
pub(crate) fn build(
    prelude: &str,
    env: &BTreeMap<String, String>,
    secrets: &Secrets,
    command: &str,
) -> Result<String, String> {
    let mut script = String::from(prelude);
    let hidden = [CERTIFICATE, CERTIFICATE_PASSWORD, PROFILE];
    let exported = secrets
        .iter()
        .filter(|(k, _)| !hidden.contains(&k.as_str()));
    for (name, value) in env.iter().chain(exported) {
        if !is_name(name) {
            return Err(format!("{name:?} is no name for a setting"));
        }
        if value.contains('\0') {
            return Err(format!("the value of {name} holds a zero byte"));
        }
        script += &format!("export {name}={}\n", sh_quote(value));
    }
    script += &format!("cd repo\nset -euo pipefail\n{command}");
    Ok(script)
}

fn is_name(name: &str) -> bool {
    !name.starts_with(|c: char| c.is_ascii_digit())
        && !name.is_empty()
        && name.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')
}

/// A pattern of `artifact_paths` or `artifact_paths_on_failure`: `*` and `?` inside one
/// folder, `**` any number of folders, and at the end what is in the folder.
#[derive(Debug)]
pub(crate) struct Pattern(Vec<String>);

impl Pattern {
    pub(crate) fn parse(text: &str) -> Result<Self, String> {
        let mut parts: Vec<String> = text
            .split('/')
            .filter(|p| !p.is_empty() && *p != ".")
            .map(String::from)
            .collect();
        let bad = text.starts_with('/') || text.contains(['\0', '\n']);
        if bad || parts.is_empty() || parts.iter().any(|p| p == "..") {
            return Err(format!(
                "{text:?} is no pattern of files inside the project"
            ));
        }
        if parts.last().is_some_and(|p| p == "**") {
            parts.push("*".into());
        }
        Ok(Self(parts))
    }

    /// The folder below which everything that matches lies.
    fn root(&self) -> String {
        let folders = self.0.iter().take(self.0.len() - 1);
        let fixed = folders.take_while(|p| !p.contains(['*', '?']));
        fixed.fold(String::from("."), |all, p| all + "/" + p)
    }

    pub(crate) fn matches(&self, path: &str) -> bool {
        let path: Vec<&str> = path.split('/').collect();
        let fits = |p: &String, name: &&str| {
            let one = |p: &u8, n: &u8| *p == b'?' || p == n;
            glob(p.as_bytes(), name.as_bytes(), |p| *p == b'*', one)
        };
        glob(&self.0, &path, |p| p == "**", fits)
    }
}

/// Compare `text` with a pattern in which a star stands for any number of items.
/// Customers write the patterns and name the files, so this never tries again more
/// than the last star: the time grows with the two lengths, whatever is in them.
fn glob<P, T>(
    pattern: &[P],
    text: &[T],
    is_star: impl Fn(&P) -> bool,
    fits: impl Fn(&P, &T) -> bool,
) -> bool {
    let (mut p, mut t) = (0, 0);
    // The place behind the last star, and up to where the star reaches.
    let mut star = None;
    while t < text.len() {
        match pattern.get(p) {
            Some(part) if is_star(part) => {
                p += 1;
                star = Some((p, t));
            }
            Some(part) if fits(part, &text[t]) => {
                p += 1;
                t += 1;
            }
            _ => {
                let Some((behind, reach)) = star else {
                    return false;
                };
                (p, t) = (behind, reach + 1);
                star = Some((p, t));
            }
        }
    }
    pattern[p..].iter().all(is_star)
}

/// List what could be a result: `d ./folder` and `f ./file`. All folders come before
/// the files, and a folder before what is in it.
pub(crate) fn list(patterns: &[Pattern]) -> String {
    let roots: BTreeSet<String> = patterns.iter().map(Pattern::root).collect();
    let roots: Vec<String> = roots.iter().map(|r| sh_quote(r)).collect();
    format!(
        r#"cd repo
for kind in d f; do
  for root in {roots}; do
    if [ -d "$root" ]; then
      find "$root" -name .git -prune -o -type $kind -exec printf "$kind %s\n" {{}} +
    fi
  done
done"#,
        roots = roots.join(" "),
    )
}

/// One result of a build.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub(crate) struct Found {
    /// Below the project folder.
    pub(crate) path: String,
    pub(crate) is_folder: bool,
}

impl Found {
    /// Read a line of [`list`]. `None` when nobody could name it.
    fn read(line: &[u8]) -> Option<Self> {
        if line.len() > MAX_PATH {
            return None;
        }
        let line = std::str::from_utf8(line).ok()?;
        let (kind, path) = line.split_once(" ./")?;
        Some(Self {
            path: path.to_string(),
            is_folder: kind == "d",
        })
    }

    /// Put it into [`RESULT`], a folder as a zip, and tell size and checksum.
    pub(crate) fn pack(&self, platform: Platform) -> String {
        let path = sh_quote(&format!("repo/{}", self.path));
        let a_file = format!("ln {path} {RESULT} 2> /dev/null || cp {path} {RESULT}");
        self.put(platform, &a_file)
    }

    /// The same for a build that has failed: a program that it has left may still write into
    /// the file, so a copy goes out.
    pub(crate) fn copy(&self, platform: Platform) -> String {
        let path = sh_quote(&format!("repo/{}", self.path));
        self.put(platform, &format!("cp {path} {RESULT}"))
    }

    fn put(&self, platform: Platform, a_file: &str) -> String {
        let path = sh_quote(&format!("repo/{}", self.path));
        let put = if self.is_folder {
            platform.zip(&path, RESULT)
        } else {
            a_file.to_string()
        };
        format!(
            "set -euo pipefail\n\
             rm -f {RESULT}\n\
             {put}\n\
             size=\"$(wc -c < {RESULT})\"\n\
             sum=\"$({sum} < {RESULT})\"\n\
             printf 'packed %s %s\\n' \"$((size))\" \"${{sum%% *}}\"",
            sum = platform.sha256(),
        )
    }
}

/// Size and checksum from the output of [`Found::pack`].
pub(crate) fn packed(line: &[u8]) -> Option<(u64, String)> {
    let line = std::str::from_utf8(line).ok()?;
    let (size, sum) = line.strip_prefix("packed ")?.split_once(' ')?;
    Some((size.parse().ok()?, sum.to_string()))
}

/// The results of a build, from the lines of [`list`].
#[derive(Debug, Default)]
pub(crate) struct Results {
    listed: usize,
    found: BTreeSet<Found>,
    /// The patterns that something matches, by their place in the list.
    used: BTreeSet<usize>,
}

impl Results {
    /// Read a line. An error says why this is not all; the rest of the list changes
    /// nothing then. The name of the list in the order belongs behind its text.
    pub(crate) fn add(&mut self, line: &[u8], patterns: &[Pattern]) -> Result<(), String> {
        self.listed += 1;
        if self.listed > MAX_LISTED {
            return Err(format!(
                "name smaller folders, more than {MAX_LISTED} files lie in those of"
            ));
        }
        let Some(new) = Found::read(line) else {
            return Ok(());
        };
        let places = (0..patterns.len()).filter(|&i| patterns[i].matches(&new.path));
        let places: Vec<usize> = places.collect();
        if places.is_empty() {
            return Ok(());
        }
        self.used.extend(places);
        // What lies in a folder that is a result itself is left out.
        let inside = |f: &Found| {
            let below = new.path.strip_prefix(f.path.as_str());
            f.is_folder && below.is_some_and(|rest| rest.starts_with('/'))
        };
        if !self.found.iter().any(inside) {
            self.found.insert(new);
        }
        if self.found.len() > MAX_RESULTS {
            return Err(format!(
                "a build can return only {MAX_RESULTS} files, and more than {MAX_RESULTS} files match"
            ));
        }
        Ok(())
    }

    /// Whether something matches the pattern at this place of the list.
    pub(crate) fn has_match(&self, place: usize) -> bool {
        self.used.contains(&place)
    }

    /// Give each result its name at the service.
    pub(crate) fn named(self) -> Vec<(String, Found)> {
        let mut names = HashSet::from([STATEMENT.to_string()]);
        let with_name = |f: Found| {
            let name = service_name(&f);
            let mut unique = name.clone();
            let mut n = 2;
            while !names.insert(unique.clone()) {
                let prefix = format!("{n}-");
                // The front goes, the ending says what the file is.
                let over = (prefix.len() + name.len()).saturating_sub(MAX_NAME);
                unique = prefix + &name[over..];
                n += 1;
            }
            (unique, f)
        };
        self.found.into_iter().map(with_name).collect()
    }
}

/// Under this name the tool of the customer puts what this Mac has signed beside the
/// results, so none of them gets it.
const STATEMENT: &str = "iogrid-build.intoto.jsonl";

fn service_name(found: &Found) -> String {
    let base = found.path.rsplit('/').next().unwrap_or_default();
    let allowed = |c: char| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '+' | '-');
    let mut name: String = base
        .chars()
        .map(|c| if allowed(c) { c } else { '_' })
        .collect();
    if found.is_folder {
        name += ".zip";
    }
    let name = &name[name.len().saturating_sub(MAX_NAME)..];
    match name.strip_prefix('.') {
        Some(rest) => format!("_{rest}"),
        None => name.to_string(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clone_checkout_fragment_uses_fetch_head_for_non_default_branch() {
        // #836, see the function.
        let frag = git_clone_checkout_fragment(
            "https://github.com/foo/bar",
            "fix/701-client-browse-routes",
        );
        assert!(frag.contains("git fetch origin 'fix/701-client-browse-routes'"));
        assert!(frag.contains("git checkout FETCH_HEAD"));
        assert!(!frag.contains("git checkout 'fix/701-client-browse-routes'"));
        assert!(frag.contains("git clone --depth 50 'https://github.com/foo/bar' repo"));
    }

    #[test]
    fn only_a_public_https_address_is_cloned() {
        assert!(clone("https://github.com/foo/bar.git", "").is_ok());
        assert!(clone("https://github.com/foo/bar@2.git", "main").is_ok());
        for bad in [
            "git@example.com:foo/bar.git",
            "ssh://git@github.com/foo/bar",
            "https://user:token@github.com/foo/bar",
            "https://",
            "file:///etc",
            "--upload-pack=x",
            "",
        ] {
            assert!(clone(bad, "main").is_err(), "{bad}");
        }
        assert!(clone("https://github.com/foo/bar", "--upload-pack=x").is_err());
    }

    #[test]
    fn settings_are_quoted_and_checked() {
        let one = |k: &str, v: &str| BTreeMap::from([(k.to_string(), v.to_string())]);
        let none = Secrets::default();
        let script = build("", &one("A_1", "it's; $x"), &none, "make").unwrap();
        assert_eq!(
            script,
            "export A_1='it'\\''s; $x'\ncd repo\nset -euo pipefail\nmake"
        );
        for bad in ["", "1A", "A-B", "A;b", "A B"] {
            assert!(build("", &one(bad, "x"), &none, "make").is_err(), "{bad}");
        }
        assert!(build("", &one("A", "x\0y"), &none, "make").is_err());
    }

    fn secrets(list: &[(&str, &str)]) -> Secrets {
        let pairs = list.iter().map(|(k, v)| (k.to_string(), v.to_string()));
        pairs.collect()
    }

    #[test]
    fn the_signing_key_is_not_exported() {
        let s = secrets(&[
            ("IOS_CERTIFICATE_P12", "Y2VydA=="),
            ("IOS_CERTIFICATE_PASSWORD", "pw-of-cert"),
            ("IOS_PROVISIONING_PROFILE", "cHJvZg=="),
            ("API_TOKEN", "tok-1"),
        ]);
        let script = build("", &BTreeMap::new(), &s, "make").unwrap();
        assert!(script.contains("export API_TOKEN='tok-1'"));
        assert!(!script.contains("CERTIFICATE") && !script.contains("PROFILE"));
        let signing = signing(&s).unwrap();
        assert!(signing.contains("'Y2VydA=='") && signing.contains("'pw-of-cert'"));
        assert!(super::signing(&secrets(&[("API_TOKEN", "x")])).is_none());
    }

    fn pattern(text: &str) -> Pattern {
        Pattern::parse(text).unwrap()
    }

    #[test]
    fn patterns_match_like_the_contract_says() {
        for (p, path, expected) in [
            ("build/**/*.ipa", "build/App.ipa", true),
            ("build/**/*.ipa", "build/a/b/App.ipa", true),
            ("build/**/*.ipa", "other/App.ipa", false),
            ("build/*.ipa", "build/a/App.ipa", false),
            (
                "build/**/*-iphonesimulator/*.app",
                "build/Release-iphonesimulator/A.app",
                true,
            ),
            (
                "build/**/*-iphonesimulator/*.app",
                "build/Release-iphoneos/A.app",
                false,
            ),
            ("./out/", "out", true),
            ("out/**", "out", false),
            ("out/**", "out/a/b", true),
            ("**/*.log", "x.log", true),
            ("App-?.ipa", "App-1.ipa", true),
            ("App-?.ipa", "App-12.ipa", false),
            ("**", "a", true),
            ("a/**/b/**/c", "a/x/b/b/y/c", true),
            ("a/**/b/**/c", "a/x/y/c", false),
            ("a*b*c", "aXbXbXc", true),
            ("a*b*c", "aXbXbX", false),
            ("*.ipa", ".ipa", true),
        ] {
            assert_eq!(pattern(p).matches(path), expected, "{p} {path}");
        }
        for bad in ["/etc/passwd", "../x", "a/../../x", "", "/", "a\nb"] {
            assert!(Pattern::parse(bad).is_err(), "{bad:?}");
        }
    }

    #[test]
    fn only_the_folders_of_the_patterns_are_searched() {
        assert_eq!(pattern("build/ios/**/*.ipa").root(), "./build/ios");
        assert_eq!(pattern("build/App.ipa").root(), "./build");
        assert_eq!(pattern("**/*.ipa").root(), ".");
        assert_eq!(pattern("App.ipa").root(), ".");
    }

    // With a matcher that tries every star again this takes longer than the Mac lives.
    #[test]
    fn many_stars_take_no_time() {
        let began = std::time::Instant::now();
        let stars = pattern(&format!("build/{}b", "*a".repeat(200)));
        assert!(!stars.matches(&format!("build/{}", "a".repeat(250))));
        let folders = pattern(&format!("{}b", "**/a/".repeat(100)));
        assert!(!folders.matches(&"a/".repeat(2000)));
        assert!(began.elapsed() < std::time::Duration::from_secs(5));
    }

    /// The results from these lines, or why there are none.
    fn results(patterns: &[Pattern], lines: &[&str]) -> Result<Vec<String>, String> {
        let mut results = Results::default();
        for l in lines {
            results.add(l.as_bytes(), patterns)?;
        }
        Ok(results.named().into_iter().map(|r| r.0).collect())
    }

    #[test]
    fn a_folder_is_one_result_and_names_are_unique() {
        let long = format!("f ./other/{}.ipa", "x".repeat(200));
        let names = results(
            &[pattern("build/**"), pattern("other/*")],
            &[
                "d ./build",
                "d ./build/My App.xcarchive",
                "d ./build/My App.xcarchive/Products",
                "f ./build/My App.xcarchive/Info.plist",
                "f ./build/a.ipa",
                "f ./build/a.ipa",
                "f ./build/.hidden",
                "f ./elsewhere/a.ipa",
                "noise",
                "f ./other/a.ipa",
                &long,
            ],
        )
        .unwrap();
        assert_eq!(names[..3], ["_hidden", "My_App.xcarchive.zip", "a.ipa"]);
        assert_eq!(names[3], "2-a.ipa");
        assert!(names[4].len() == MAX_NAME && names[4].ends_with("x.ipa"));
        assert_eq!(names.len(), 5);
        // The statement about the results goes under this name.
        let taken = results(&[pattern("*")], &["f ./iogrid-build.intoto.jsonl"]).unwrap();
        assert_eq!(taken, ["2-iogrid-build.intoto.jsonl"]);
    }

    // The list comes out of the build's place and can be invented.
    #[test]
    fn a_list_without_end_is_given_up() {
        let same: Vec<String> = (0..60).map(|n| format!("f ./{n}/a.ipa")).collect();
        let same: Vec<&str> = same.iter().map(String::as_str).collect();
        let all = [pattern("**")];
        let names = results(&all, &same[..50]).unwrap();
        assert_eq!(names.len(), 50);
        assert!(names.contains(&"50-a.ipa".to_string()));
        assert!(results(&all, &same)
            .unwrap_err()
            .contains("more than 50 files"));
        let noise = vec!["f ./x"; MAX_LISTED + 1];
        let why = results(&[pattern("nothing")], &noise).unwrap_err();
        assert!(why.contains("name smaller folders"), "{why}");
        let mut line = String::from("f ./");
        line += &"x".repeat(MAX_PATH);
        assert_eq!(results(&all, &[&line]), Ok(vec![]));
    }

    #[test]
    fn size_and_checksum_are_read_back() {
        assert_eq!(packed(b"packed 12 ab34"), Some((12, "ab34".into())));
        assert_eq!(packed(b"ditto: something"), None);
    }
}
