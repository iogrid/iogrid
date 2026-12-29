//! What this Mac is, in the words of its own system. Nothing here is made up, changed or kept.
//!
//! It runs in a process of its own for each question, so a crash inside Apple's framework ends nothing else, and
//! what the framework leaves in the memory goes with the process. macOS gives the first two values only to the
//! person who is signed in, not to the account of a service and not to root: so that process runs as the person
//! (`crates/core/src/reader.rs`).

use std::io::Write;

use zeroize::Zeroizing;

use crate::help::MAX_VALUES;
use crate::No;

/// The nine values, in the order of [`json`]: contract, section 4.
const NAMES: [&str; 9] = [
    "one_time_password",
    "machine_id",
    "serial_number",
    "machine_number",
    "model",
    "macos",
    "build",
    "cfnetwork",
    "darwin",
];
/// None is longer.
const LONGEST: usize = 512;

/// Asks this Mac. [`No::Macos`] when this macOS does not give it, [`No::Failed`] when it did not work, and nowhere
/// why.
pub fn values() -> Result<Zeroizing<Vec<u8>>, No> {
    #[cfg(target_os = "macos")]
    return apple::values();
    #[cfg(not(target_os = "macos"))]
    Err(No::Macos)
}

/// macOS 27 wants a right that only Apple's own programs have, and nothing here goes around that. Older ones than
/// 15 were never tried.
pub fn is_known(major: u32) -> bool {
    (15..=26).contains(&major)
}

#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
fn major(macos: &str) -> u32 {
    let major = macos.split('.').next().and_then(|m| m.parse().ok());
    major.unwrap_or(0)
}

/// The JSON of the contract. All of them, or nothing.
#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
fn json(values: &[Zeroizing<String>; NAMES.len()], time: u64) -> Result<Zeroizing<Vec<u8>>, No> {
    if values.iter().any(|v| v.is_empty() || v.len() > LONGEST) {
        return Err(No::Failed);
    }
    // It does not grow, so it leaves nothing behind.
    let mut text = Zeroizing::new(Vec::with_capacity(4 * MAX_VALUES));
    let mut before = "{";
    for (name, value) in NAMES.iter().zip(values) {
        write!(*text, "{before}\"{name}\":").map_err(|_| No::Failed)?;
        serde_json::to_writer(&mut *text, value.as_str()).map_err(|_| No::Failed)?;
        before = ",";
    }
    write!(*text, ",\"version\":1,\"time\":{time}}}").map_err(|_| No::Failed)?;
    if text.len() > MAX_VALUES {
        return Err(No::Failed);
    }
    Ok(text)
}

/// Apple's framework, asked in the ordinary way, with the functions of Objective-C itself. An exception ends this
/// process.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
mod apple {
    use std::ffi::{c_char, c_int, c_void, CStr};
    use std::ptr::{null, NonNull};

    use zeroize::Zeroizing;

    use super::{is_known, json, major};
    use crate::No;

    /// An object or a class.
    type Id = NonNull<c_void>;
    type Selector = *const c_void;

    #[cfg_attr(target_os = "macos", link(name = "objc"))]
    extern "C" {
        fn objc_getClass(name: *const c_char) -> Option<Id>;
        fn sel_registerName(name: *const c_char) -> Selector;
        fn objc_msgSend();
        fn objc_autoreleasePoolPush() -> *mut c_void;
    }
    // For NSString, NSDictionary and NSBundle.
    #[cfg_attr(target_os = "macos", link(name = "Foundation", kind = "framework"))]
    extern "C" {}
    extern "C" {
        fn dlopen(path: *const c_char, mode: c_int) -> *mut c_void;
        fn sysctlbyname(
            name: *const c_char,
            old: *mut c_void,
            old_size: *mut usize,
            new: *const c_void,
            new_size: usize,
        ) -> c_int;
    }
    const RTLD_NOW: c_int = 2;

    fn class(name: &CStr) -> Option<Id> {
        // SAFETY: the name ends with a zero byte.
        unsafe { objc_getClass(name.as_ptr()) }
    }

    fn selector(name: &CStr) -> Selector {
        // SAFETY: the name ends with a zero byte.
        unsafe { sel_registerName(name.as_ptr()) }
    }

    /// Sends a question that is answered with yes or no.
    ///
    /// # Safety
    /// `to` answers `name`, with one byte, and takes `with`.
    unsafe fn is(to: Id, name: &CStr, with: *const c_void) -> bool {
        type Sent = unsafe extern "C" fn(Id, Selector, *const c_void) -> i8;
        // SAFETY: a message is sent with the signature of its method.
        let send = unsafe { std::mem::transmute::<unsafe extern "C" fn(), Sent>(objc_msgSend) };
        // SAFETY: as the caller says.
        unsafe { send(to, selector(name), with) != 0 }
    }

    /// Sends a question that is answered with an object. `None`: nobody answers it, or with nothing.
    ///
    /// # Safety
    /// `to` is an object or a class of NSObject. Its method of that name takes an object if there is one in
    /// `with`, and else nothing, and answers with an object.
    unsafe fn asks(to: Id, name: &CStr, with: Option<Id>) -> Option<Id> {
        type Bare = unsafe extern "C" fn(Id, Selector) -> Option<Id>;
        type With = unsafe extern "C" fn(Id, Selector, Id) -> Option<Id>;
        let what = selector(name);
        // SAFETY: every object of NSObject has this one.
        if !unsafe { is(to, c"respondsToSelector:", what) } {
            return None;
        }
        // SAFETY: a message is sent with the signature of its method, as the caller says.
        unsafe {
            match with {
                None => std::mem::transmute::<unsafe extern "C" fn(), Bare>(objc_msgSend)(to, what),
                Some(it) => {
                    std::mem::transmute::<unsafe extern "C" fn(), With>(objc_msgSend)(to, what, it)
                }
            }
        }
    }

    fn string(text: &CStr) -> Option<Id> {
        type Sent = unsafe extern "C" fn(Id, Selector, *const c_char) -> Option<Id>;
        let of = class(c"NSString")?;
        // SAFETY: `+[NSString stringWithUTF8String:]` copies the text, which ends with a zero byte.
        unsafe {
            let send = std::mem::transmute::<unsafe extern "C" fn(), Sent>(objc_msgSend);
            send(of, selector(c"stringWithUTF8String:"), text.as_ptr())
        }
    }

    /// Whether an object is one of this class.
    fn is_a(it: Id, name: &CStr) -> bool {
        // SAFETY: every object that comes from the framework is one of NSObject.
        class(name).is_some_and(|c| unsafe { is(it, c"isKindOfClass:", c.as_ptr()) })
    }

    /// The text of an NSString.
    fn text(it: Id) -> Option<Zeroizing<String>> {
        type Sent = unsafe extern "C" fn(Id, Selector) -> *const c_char;
        if !is_a(it, c"NSString") {
            return None;
        }
        // SAFETY: it is an NSString, and what `UTF8String` leads to lives as long as the pool of `values`.
        unsafe {
            let send = std::mem::transmute::<unsafe extern "C" fn(), Sent>(objc_msgSend);
            let bytes = send(it, selector(c"UTF8String"));
            if bytes.is_null() {
                return None;
            }
            let text = CStr::from_ptr(bytes).to_str().ok()?;
            Some(Zeroizing::new(text.to_owned()))
        }
    }

    /// What is under a name in an NSDictionary, if that is text.
    fn entry(of: Id, name: &CStr) -> Option<Zeroizing<String>> {
        if !is_a(of, c"NSDictionary") {
            return None;
        }
        let name = string(name)?;
        // SAFETY: `-[NSDictionary objectForKey:]` takes an object and answers with one.
        text(unsafe { asks(of, c"objectForKey:", Some(name)) }?)
    }

    /// What the kernel says under this name.
    fn system(name: &CStr) -> Option<Zeroizing<String>> {
        let mut value = Zeroizing::new([0u8; 256]);
        let mut size = value.len();
        // SAFETY: it writes at most `size` bytes, and that is the length of `value`.
        let failed = unsafe {
            sysctlbyname(
                name.as_ptr(),
                value.as_mut_ptr().cast(),
                &mut size,
                null(),
                0,
            )
        };
        if failed != 0 {
            return None;
        }
        let text = CStr::from_bytes_until_nul(&value[..]).ok()?.to_str().ok()?;
        Some(Zeroizing::new(text.to_owned()))
    }

    pub(super) fn values() -> Result<Zeroizing<Vec<u8>>, No> {
        let macos = system(c"kern.osproductversion").ok_or(No::Failed)?;
        if !is_known(major(&macos)) {
            return Err(No::Macos);
        }
        let framework = c"/System/Library/PrivateFrameworks/AOSKit.framework/AOSKit";
        // SAFETY: the path ends with a zero byte. The pool ends with this process.
        let there = unsafe {
            objc_autoreleasePoolPush();
            !dlopen(framework.as_ptr(), RTLD_NOW).is_null()
        };
        let of = class(c"AOSUtilities").filter(|_| there).ok_or(No::Macos)?;
        // The number is the framework's own word for whoever uses this Mac.
        let person = string(c"-2").ok_or(No::Failed)?;
        // SAFETY: these take an object, nothing and nothing, and answer with objects.
        let (both, serial, number) = unsafe {
            (
                asks(of, c"retrieveOTPHeadersForDSID:", Some(person)),
                asks(of, c"machineSerialNumber", None),
                asks(of, c"machineUDID", None),
            )
        };
        let time = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH);
        let all = || {
            let path = string(c"/System/Library/Frameworks/CFNetwork.framework")?;
            // SAFETY: `+[NSBundle bundleWithPath:]` takes an object, `-infoDictionary` nothing.
            let about = unsafe {
                let bundle = asks(class(c"NSBundle")?, c"bundleWithPath:", Some(path))?;
                asks(bundle, c"infoDictionary", None)?
            };
            let both = both?;
            Some([
                entry(both, c"X-Apple-MD")?,
                entry(both, c"X-Apple-MD-M")?,
                text(serial?)?,
                text(number?)?,
                system(c"hw.model")?,
                macos,
                system(c"kern.osversion")?,
                entry(about, c"CFBundleVersion")?,
                system(c"kern.osrelease")?,
            ])
        };
        json(
            &all().ok_or(No::Failed)?,
            time.unwrap_or_default().as_secs(),
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn it_is_the_json_of_the_contract_or_nothing() {
        let v = crate::tests::vectors();
        let want = v["answer"]["values"].as_str().unwrap();
        let made_up: serde_json::Value = serde_json::from_str(want).unwrap();
        let value = |name: &str| Zeroizing::new(made_up[name].as_str().unwrap().to_owned());
        let good = NAMES.map(value);
        let got = json(&good, made_up["time"].as_u64().unwrap()).unwrap();
        assert_eq!(std::str::from_utf8(&got), Ok(want));
        for wrong in ["".into(), "x".repeat(LONGEST + 1)] {
            let mut values = good.clone();
            values[4] = Zeroizing::new(wrong);
            assert!(json(&values, 1) == Err(No::Failed));
        }
        // What has to be written in another way stays one text.
        let mut values = good.clone();
        values[4] = Zeroizing::new("a\"b\\\n".into());
        let got: serde_json::Value = serde_json::from_slice(&json(&values, 1).unwrap()).unwrap();
        assert_eq!(got["model"], "a\"b\\\n");
        // The longest ones have no room.
        let values = NAMES.map(|_| Zeroizing::new("x".repeat(LONGEST)));
        assert!(json(&values, 1) == Err(No::Failed));
    }

    #[test]
    fn a_macos_of_later_is_left_alone() {
        for (version, known) in [
            ("15.0", true),
            ("15.7.7", true),
            ("26.6.2", true),
            ("14.8", false),
            ("27.0", false),
            ("27", false),
            ("", false),
            ("x", false),
        ] {
            assert_eq!(is_known(major(version)), known, "{version}");
        }
        if !cfg!(target_os = "macos") {
            assert!(values() == Err(No::Macos));
        }
    }
}
