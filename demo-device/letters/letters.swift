// letters
//
// Runs INSIDE the simulated iPhone (`simctl spawn <udid> letters`) and is the keyboard of the visitor: all that he types
// goes through here, one after the other, so that no letter can overtake another. iOS knows keyboards that send Unicode
// (HID table 0x10, one unit of UTF-16 after the other), and this is one: ß and 好 are as good as a, no key is held for a
// capital letter, and iOS makes no curly quotes of straight ones. Nothing goes through the clipboard: iOS puts blanks
// around what is pasted beside a word, and some fields refuse it.
//
// Standard input, a line for each: "text <its UTF-8 as hexadecimal digits>" or "key <number in the HID table 7>" for
// enter, delete and the like. Standard output: "ready <its process number>", then "done" for each line; "no: ..." and an end when it cannot
// type. The end of standard input ends it. It never says what it types.
// The service for input events is made as tapflow (MIT) does it: THIRD_PARTY.md.

import Foundation
import ObjectiveC

func answer(_ text: String) {
    print(text)
    fflush(stdout)
}

func fail(_ text: String) -> Never {
    answer("no: \(text)")
    exit(1)
}

func framework(_ path: String) -> UnsafeMutableRawPointer {
    guard let there = dlopen("/System/Library/" + path, RTLD_NOW) else { fail("no \(path)") }
    return there
}

// MARK: - The keyboard of glass

/// iOS leaves it away for every app once somebody has used a key at a cable, unless these settings say no. With them it is
/// there again after a tap on a field (measured with iOS 26.5; the first one alone did not do it). Each key turns them back, a letter
/// does not, so they are written after each key.
func keepGlass() {
    _ = framework("PrivateFrameworks/TextInput.framework/TextInput")
    let shared = NSSelectorFromString("sharedPreferencesController")
    if let type = NSClassFromString("TIPreferencesController") as? NSObject.Type, type.responds(to: shared),
       let settings = type.perform(shared)?.takeUnretainedValue() as? NSObject,
       settings.responds(to: NSSelectorFromString("setAutomaticMinimizationEnabled:")) {
        settings.setValue(false, forKey: "automaticMinimizationEnabled")
        let write = NSSelectorFromString("synchronizePreferences")
        if settings.responds(to: write) { settings.perform(write) }
    }
    UserDefaults(suiteName: "com.apple.keyboard.preferences")?.set(false, forKey: "AutomaticMinimizationEnabled")
}

// MARK: - The keyboard of the visitor

/// What iOS asks about the keyboard.
final class Answers: NSObject {
    private let pages: [String: Any] = [
        "PrimaryUsagePage": 1, "PrimaryUsage": 6, "DeviceUsagePairs": [["DeviceUsagePage": 1, "DeviceUsage": 6]], "Transport": "USB",
    ]

    @objc(propertyForKey:forService:) func property(_ key: String, _ service: AnyObject) -> Any? { return pages[key] }
    @objc(setProperty:forKey:forService:) func set(_ value: Any?, _ key: String, _ service: AnyObject) -> Bool { return false }
    @objc(copyEventMatching:forService:) func event(_ matching: NSDictionary?, _ service: AnyObject) -> AnyObject? { return nil }
    @objc(setOutputEvent:forService:) func output(_ event: AnyObject, _ service: AnyObject) -> Bool { return false }
    @objc(notification:withProperty:forService:) func heard(_ kind: Int, _ property: NSDictionary?, _ service: AnyObject) {}
}

/// (allocator, time, bytes, their number, encoding, options, quality). C passes the last one, a fraction, by a way of its own.
typealias MakeUnicode = @convention(c) (OpaquePointer?, UInt64, UnsafePointer<UInt8>, Int, UInt32, UInt32, Double) -> OpaquePointer?
let utf16: UInt32 = 1 // little endian

/// (allocator, time, table, number in it, is it down, options)
typealias MakeKey = @convention(c) (OpaquePointer?, UInt64, UInt32, UInt32, Bool, UInt32) -> OpaquePointer?

func symbol<T>(_ name: String, _ type: T.Type) -> T {
    guard let found = dlsym(framework("Frameworks/IOKit.framework/IOKit"), name) else { fail("no \(name)") }
    return unsafeBitCast(found, to: type)
}

let makeUnicode = symbol("IOHIDEventCreateUnicodeEvent", MakeUnicode.self)
let makeKey = symbol("IOHIDEventCreateKeyboardEvent", MakeKey.self)

let answers = Answers() // the service does not keep it
let keyboard: NSObject = {
    _ = framework("PrivateFrameworks/HID.framework/HID")
    guard let type = NSClassFromString("HIDVirtualEventService") as? NSObject.Type else { fail("no service for input") }
    let made = type.init()
    made.perform(NSSelectorFromString("setDelegate:"), with: answers)
    made.perform(NSSelectorFromString("setDispatchQueue:"), with: DispatchQueue(label: "keyboard"))
    made.perform(NSSelectorFromString("activate"))
    return made
}()

func give(_ event: OpaquePointer?) {
    let name = NSSelectorFromString("dispatchEvent:")
    guard let event = event, let code = class_getMethodImplementation(type(of: keyboard), name) else { fail("no event") }
    defer { Unmanaged<AnyObject>.fromOpaque(UnsafeRawPointer(event)).release() }
    typealias Call = @convention(c) (NSObject, Selector, OpaquePointer) -> Bool
    guard unsafeBitCast(code, to: Call.self)(keyboard, name, event) else { fail("iOS does not take what is typed") }
}

func write(_ text: String) {
    for unit in text.utf16 {
        give(makeUnicode(nil, mach_absolute_time(), [UInt8(unit & 0xff), UInt8(unit >> 8)], 2, utf16, 0, 1))
        usleep(4_000)
    }
}

let delete: UInt32 = 42

/// Down and up with nothing between them: on a busy machine a pause could become long, and iOS repeats a key that is held.
/// Delete goes in as its letter: fields and pages of the web hear the same, and the keyboard of glass stays where it is.
func press(_ key: UInt32) {
    if key == delete {
        write("\u{8}")
    } else {
        give(makeKey(nil, mach_absolute_time(), 7, key, true, 0))
        give(makeKey(nil, mach_absolute_time(), 7, key, false, 0))
    }
    usleep(12_000)
    if key != delete { keepGlass() }
}

// MARK: - What comes in

func text(_ digits: Substring) -> String? {
    var bytes: [UInt8] = []
    var rest = digits
    while !rest.isEmpty {
        guard let byte = UInt8(rest.prefix(2), radix: 16) else { return nil }
        bytes.append(byte)
        rest = rest.dropFirst(2)
    }
    return String(decoding: bytes, as: UTF8.self)
}

keepGlass()
_ = makeUnicode
_ = makeKey
_ = keyboard
usleep(300_000) // iOS drops what comes in the first moment of a new service: 50 ms were too early, 100 were not
answer("ready \(getpid())")
while let line = readLine() {
    let words = line.split(separator: " ")
    if words.count == 2, words[0] == "text", let text = text(words[1]) {
        write(text)
    } else if words.count == 2, words[0] == "key", let key = UInt32(words[1]) {
        press(key)
    } else {
        fail("a line that says nothing")
    }
    answer("done")
}
