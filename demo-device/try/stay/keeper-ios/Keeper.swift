// Keeper is the app of the trial of an iPhone that stays: it keeps things in every way that apps do, and says when it is opened what it has
// found. A sign-in in the keychain, a setting, a cookie, a file, a file in the folder that apps of one maker share, a database, and a count in a file
// that it has in its memory. Each touch counts one up in all of them. While it is open it writes without a pause: into the database, and the same number
// first into its own folder and then into the shared one, so that a copy that is not of one moment is seen.
//
// What it has found goes into a file of the folder that iOS empties, which is in no package: so it is never the word of an earlier phone.
import Darwin
import Security
import SQLite3
import UIKit

enum Keep {
    static let manager = FileManager.default
    static let documents = manager.urls(for: .documentDirectory, in: .userDomainMask)[0]
    static let caches = manager.urls(for: .cachesDirectory, in: .userDomainMask)[0]
    static let shared = manager.containerURL(forSecurityApplicationGroupIdentifier: "group.io.iogrid.keeper")
    static let item: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: "keeper", kSecAttrAccount: "sign-in"]

    static var database: OpaquePointer?
    static var mapped: UnsafeMutablePointer<Int64>?
    static var beats = 0
    static var touches = 0

    static func read(_ file: URL) -> String? { try? String(contentsOf: file, encoding: .utf8) }

    static func write(_ text: String, _ file: URL) { try? text.write(to: file, atomically: true, encoding: .utf8) }

    static func number(_ name: String, in folder: URL? = nil) -> Int { Int(read((folder ?? documents).appendingPathComponent(name)) ?? "") ?? 0 }

    /// The number of this phone lies in the keychain, and beside it in a file: both have to be the same.
    static func signIn() -> (String, String) {
        let file = documents.appendingPathComponent("phone.txt")
        var ask = item
        ask[kSecReturnData] = true
        var found: CFTypeRef?
        let how = SecItemCopyMatching(ask as CFDictionary, &found)
        if how == errSecSuccess {
            let has = String(decoding: (found as? Data) ?? Data(), as: UTF8.self)
            return (read(file) == has ? "SAME" : "LOST-another-file", has)
        }
        guard how == errSecItemNotFound else { return ("LOST-error\(how)", "none") }
        if read(file) != nil { return ("LOST-keychain-is-empty", "none") }
        let new = UUID().uuidString
        var add = item
        add[kSecValueData] = Data(new.utf8)
        add[kSecAttrAccessible] = kSecAttrAccessibleAfterFirstUnlock
        let wrote = SecItemAdd(add as CFDictionary, nil)
        write(new, file)
        return (wrote == errSecSuccess ? "NEW" : "LOST-error\(wrote)", new)
    }

    static func file(_ folder: URL?) -> String {
        guard let folder else { return "NONE" }
        let path = folder.appendingPathComponent("kept.txt")
        if let has = read(path) { return has == "kept" ? "SAME" : "LOST" }
        write("kept", path)
        return "NEW"
    }

    static func one(_ question: String) -> String {
        var ask: OpaquePointer?
        defer { sqlite3_finalize(ask) }
        guard sqlite3_prepare_v2(database, question, -1, &ask, nil) == SQLITE_OK, sqlite3_step(ask) == SQLITE_ROW, let said = sqlite3_column_text(ask, 0)
        else { return "error" }
        return String(cString: said)
    }

    static func open() -> String {
        guard sqlite3_open(documents.appendingPathComponent("rows.db").path, &database) == SQLITE_OK else { return "LOST" }
        _ = one("PRAGMA journal_mode=WAL")
        sqlite3_exec(database, "CREATE TABLE IF NOT EXISTS touches (n INTEGER PRIMARY KEY); CREATE TABLE IF NOT EXISTS beats (n INTEGER PRIMARY KEY, what TEXT)", nil, nil, nil)
        return one("PRAGMA integrity_check").split(separator: " ").joined(separator: "-")
    }

    static func map() -> Int64 {
        let file = documents.appendingPathComponent("mapped").path
        let number = Darwin.open(file, O_RDWR | O_CREAT, 0o600)
        guard number >= 0, ftruncate(number, 16384) == 0 else { return -1 }
        defer { close(number) }
        guard let at = mmap(nil, 16384, PROT_READ | PROT_WRITE, MAP_SHARED, number, 0), at != MAP_FAILED else { return -2 }
        mapped = at.bindMemory(to: Int64.self, capacity: 1)
        return mapped!.pointee
    }

    /// The two numbers that beat() has written, one after the other.
    static func moment() -> String {
        guard let shared else { return "ok" }
        let mine = number("beat.txt"), theirs = number("beat.txt", in: shared)
        beats = mine
        return mine == theirs || mine == theirs + 1 ? "ok" : "\(mine)-and-\(theirs)"
    }

    static func all() -> String {
        let (sign, phone) = signIn()
        let fine = open()
        touches = Int(one("SELECT count(*) FROM touches")) ?? -1
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "none"
        return "found sign-in=\(sign) shared=\(file(shared)) file=\(file(documents)) database=\(fine) moment=\(moment()) phone=\(phone) version=\(version)"
            + " touches=\(touches) note=\(number("note.txt")) mapped=\(map()) left=\(left()) setting=\(UserDefaults.standard.integer(forKey: "touches"))"
            + " cookie=\(cookie())"
    }

    /// How many apps are signed in: a cookie of a website, with a last day.
    static func cookie() -> String { HTTPCookieStorage.shared.cookies?.first { $0.name == "touches" }?.value ?? "0" }

    static func keepCookie() {
        let one: [HTTPCookiePropertyKey: Any] = [
            .domain: "keeper.example", .path: "/", .name: "touches", .value: "\(touches)", .expires: Date(timeIntervalSinceNow: 864_000),
        ]
        if let cookie = HTTPCookie(properties: one) { HTTPCookieStorage.shared.setCookie(cookie) }
    }

    static func touch() {
        sqlite3_exec(database, "INSERT INTO touches DEFAULT VALUES", nil, nil, nil)
        touches += 1
        write("\(touches)", documents.appendingPathComponent("note.txt"))
        mapped?.pointee = Int64(touches)
        UserDefaults.standard.set(touches, forKey: "touches")
        keepCookie()
        say("touch \(touches)")
    }

    static func say(_ line: String) {
        let file = caches.appendingPathComponent("said.txt")
        write((read(file) ?? "") + line + "\n", file)
    }

    static func zone() { say("zone \(TimeZone.current.identifier)") }

    static func beat() {
        beats += 1
        sqlite3_exec(database, "INSERT OR REPLACE INTO beats VALUES (\(beats % 1000), hex(randomblob(500)))", nil, nil, nil)
        write("\(beats)", documents.appendingPathComponent("beat.txt"))
        if let shared { write("\(beats)", shared.appendingPathComponent("beat.txt")) }
    }

    static var asks = UIBackgroundTaskIdentifier.invalid

    /// It asks iOS for more time and writes once more, as an app does that sends something first.
    static func leaves(_ app: UIApplication) {
        write("\(touches)", documents.appendingPathComponent("left.txt"))
        asks = app.beginBackgroundTask { UIApplication.shared.endBackgroundTask(asks) }
        DispatchQueue.main.asyncAfter(deadline: .now() + 3) {
            write("\(touches)", documents.appendingPathComponent("asked.txt"))
            UIApplication.shared.endBackgroundTask(asks)
        }
    }

    /// One number, when both are the same.
    static func left() -> String {
        let one = number("left.txt"), two = number("asked.txt")
        return one == two ? "\(one)" : "\(one)-and-\(two)"
    }
}

final class Glass: UILabel {
    override func touchesEnded(_: Set<UITouch>, with _: UIEvent?) { Keep.touch() }
}

@main
final class Keeper: UIResponder, UIApplicationDelegate {
    var window: UIWindow?
    let glass = Glass()
    var said = ""

    func application(_: UIApplication, didFinishLaunchingWithOptions _: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {
        said = Keep.all()
        glass.isUserInteractionEnabled = true
        glass.numberOfLines = 0
        glass.backgroundColor = .white
        glass.textColor = .black
        glass.text = said
        let page = UIViewController()
        page.view = glass
        let window = UIWindow(frame: UIScreen.main.bounds)
        window.rootViewController = page
        window.makeKeyAndVisible()
        self.window = window
        Timer.scheduledTimer(timeInterval: 0.02, target: self, selector: #selector(beat), userInfo: nil, repeats: true)
        Keep.write(said + "\n", Keep.caches.appendingPathComponent("said.txt"))
        Keep.zone()
        NotificationCenter.default.addObserver(forName: .NSSystemTimeZoneDidChange, object: nil, queue: .main) { _ in Keep.zone() }
        return true
    }

    @objc func beat() {
        Keep.beat()
        glass.text = "\(said)\n\n\(Keep.touches) touches, \(Keep.beats) beats"
    }

    func applicationDidEnterBackground(_ app: UIApplication) { Keep.leaves(app) }
}
