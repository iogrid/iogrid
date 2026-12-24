// letters
//
// Runs INSIDE the simulated iPhone (`simctl spawn <udid> letters`) and types what an American keyboard has no
// key for: ü, ß, every other script, emoji. iOS knows keyboards that send Unicode (HID table 0x10, one unit of
// UTF-16 after the other), and this is one. Nothing goes through the clipboard: iOS puts blanks around what is
// pasted beside a word, and some fields refuse it.
//
// It also asks iOS to keep the keyboard of glass on the screen, although the other keys come from a cable.
//
// Standard input: one text a line, its UTF-8 as hexadecimal digits. Standard output: "ready", then "done" for
// each text; "no: ..." and an end when it cannot type. The end of standard input ends it. It never says what it types.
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

/// iOS takes it away when keys come from a cable, unless this setting says no.
func keepGlass() {
    _ = framework("PrivateFrameworks/TextInput.framework/TextInput")
    let shared = NSSelectorFromString("sharedPreferencesController")
    guard let type = NSClassFromString("TIPreferencesController") as? NSObject.Type, type.responds(to: shared),
          let settings = type.perform(shared)?.takeUnretainedValue() as? NSObject,
          settings.responds(to: NSSelectorFromString("setAutomaticMinimizationEnabled:"))
    else { return }
    settings.setValue(false, forKey: "automaticMinimizationEnabled")
    let write = NSSelectorFromString("synchronizePreferences")
    if settings.responds(to: write) { settings.perform(write) }
}

// MARK: - The keyboard for Unicode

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

let makeUnicode: MakeUnicode = {
    guard let found = dlsym(framework("Frameworks/IOKit.framework/IOKit"), "IOHIDEventCreateUnicodeEvent") else { fail("no event for Unicode") }
    return unsafeBitCast(found, to: MakeUnicode.self)
}()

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

func press(_ unit: UInt16) -> Bool {
    let name = NSSelectorFromString("dispatchEvent:")
    guard let event = makeUnicode(nil, mach_absolute_time(), [UInt8(unit & 0xff), UInt8(unit >> 8)], 2, utf16, 0, 1),
          let code = class_getMethodImplementation(type(of: keyboard), name) else { return false }
    defer { Unmanaged<AnyObject>.fromOpaque(UnsafeRawPointer(event)).release() }
    typealias Call = @convention(c) (NSObject, Selector, OpaquePointer) -> Bool
    return unsafeBitCast(code, to: Call.self)(keyboard, name, event)
}

// MARK: - What comes in

func text(_ line: String) -> String? {
    var bytes: [UInt8] = []
    var rest = line[...]
    while !rest.isEmpty {
        guard let byte = UInt8(rest.prefix(2), radix: 16) else { return nil }
        bytes.append(byte)
        rest = rest.dropFirst(2)
    }
    return String(decoding: bytes, as: UTF8.self)
}

keepGlass()
_ = makeUnicode
_ = keyboard
usleep(300_000) // iOS drops what comes in the first moment of a new service: 50 ms were too early, 100 were not
answer("ready")
while let line = readLine() {
    guard let text = text(line) else { fail("a line that is no text") }
    for unit in text.utf16 {
        guard press(unit) else { fail("iOS does not take a letter") }
        usleep(4_000)
    }
    answer("done")
}
