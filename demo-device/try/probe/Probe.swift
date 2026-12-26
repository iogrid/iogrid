// A small app that says what has arrived in it: touches, text, its size, the answers of the
// keychain, its first picture, and when its main thread does not answer. One line of JSON each in
// Documents/heard.jsonl, with the time; the driver reads that file from outside. A finger in the lower
// left corner makes a list scroll by itself, one in the lower right corner opens a page of the web with a field for text.
// A line in Documents/do names a way out of the app, and it goes that way: a link, the share sheet, a page of the web in
// Safari's own view, a picker, a menu, or the home screen.
import AuthenticationServices
import ContactsUI
import CoreLocation
import MapKit
import PhotosUI
import SafariServices
import Security
import UIKit
import UserNotifications
import UniformTypeIdentifiers
import WebKit

enum Heard {
    static let file: FileHandle? = {
        let folder = NSHomeDirectory() + "/Documents"
        try? FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)
        let path = folder + "/heard.jsonl"
        _ = FileManager.default.createFile(atPath: path, contents: nil)
        return FileHandle(forWritingAtPath: path)
    }()

    static func tell(_ what: String, _ value: Any) {
        let line: [String: Any] = ["at": Date().timeIntervalSince1970 * 1000, "what": what, "v": value]
        guard let data = try? JSONSerialization.data(withJSONObject: line) else { return }
        file?.write(data + Data([10]))
    }
}

/// Asks the main thread twice a second whether it is there. An app that is frozen cannot say so itself.
func watchTheMainThread() {
    Thread.detachNewThread {
        while true {
            let answered = DispatchSemaphore(value: 0)
            let asked = Date()
            DispatchQueue.main.async { answered.signal() }
            if answered.wait(timeout: .now() + 0.5) == .timedOut {
                Heard.tell("frozen", 500)
                answered.wait()
                Heard.tell("free", Date().timeIntervalSince(asked) * 1000)
            }
            Thread.sleep(forTimeInterval: 0.5)
        }
    }
}

/// Puts one item into the keychain and reads it back, as every app does that keeps a sign-in.
func keychain() -> [String: Any] {
    let key: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: "probe",
        kSecAttrAccount as String: "one",
    ]
    let value = Data("hello".utf8)
    SecItemDelete(key as CFDictionary)
    var item = key
    item[kSecValueData as String] = value
    let added = SecItemAdd(item as CFDictionary, nil)
    var ask = key
    ask[kSecReturnData as String] = true
    var out: CFTypeRef?
    let read = SecItemCopyMatching(ask as CFDictionary, &out)
    return ["add": Int(added), "read": Int(read), "same": (out as? Data) == value]
}

/// Changes its colour at once when a finger comes down.
final class Pad: UIView {
    var left: () -> Void = {}
    var right: () -> Void = {}
    private var on = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        isMultipleTouchEnabled = true
        backgroundColor = .systemYellow
    }

    required init?(coder: NSCoder) { return nil }

    private func say(_ what: String, _ event: UIEvent?) {
        guard let window = window else { return }
        let size = window.bounds.size
        let fingers = (event?.allTouches ?? []).filter { $0.phase != .ended && $0.phase != .cancelled }
        let places = fingers.map { touch -> [Double] in
            let place = touch.location(in: window)
            return [Double(place.x / size.width), Double(place.y / size.height)]
        }
        Heard.tell(what, places)
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        on.toggle()
        backgroundColor = on ? .systemIndigo : .systemYellow
        say("down", event)
        guard let place = touches.first?.location(in: self), place.y > bounds.height * 0.88 else { return }
        if place.x < bounds.width * 0.1 { left() }
        if place.x > bounds.width * 0.9 { right() }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) { say("move", event) }
    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) { say("up", event) }
    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) { say("cancelled", event) }
}

/// What apps have at their edges: a list that says how far it is, two pages that say when a finger leads back to the first
/// one, drawers that hear only a finger from the very edge, a sheet with a handle near the lower edge, a slider, tabs, a map.
final class Rows: NSObject, UITableViewDataSource, UITableViewDelegate, UINavigationControllerDelegate, CLLocationManagerDelegate,
                  UITabBarControllerDelegate, MKMapViewDelegate {
    @objc func drawer(_ finger: UIScreenEdgePanGestureRecognizer) {
        if finger.state == .began { Heard.tell("drawer", finger.edges == .left ? "left" : "right") }
    }

    private var pulled = false

    @objc func handle(_ finger: UIPanGestureRecognizer) {
        if finger.state == .began { pulled = false }
        guard !pulled, finger.translation(in: finger.view).y < -200 else { return }
        pulled = true
        Heard.tell("sheet-up", true)
    }

    @objc func pressed(_ button: UIButton) { Heard.tell("button", button.tag == 0 ? "left" : "right") }

    @objc func slid(_ slider: UISlider) { Heard.tell("slider", Double(slider.value)) }

    func tabBarController(_ tabs: UITabBarController, didSelect page: UIViewController) { Heard.tell("tab", tabs.selectedIndex) }

    func mapView(_ map: MKMapView, regionDidChangeAnimated animated: Bool) {
        Heard.tell("region", [map.region.center.latitude, map.region.center.longitude])
    }

    func tableView(_ list: UITableView, numberOfRowsInSection section: Int) -> Int { return 200 }

    func tableView(_ list: UITableView, cellForRowAt at: IndexPath) -> UITableViewCell {
        let cell = UITableViewCell()
        cell.textLabel?.text = "Row \(at.row)"
        return cell
    }

    func tableView(_ list: UITableView, didSelectRowAt at: IndexPath) { Heard.tell("row", at.row) }

    func scrollViewDidScroll(_ list: UIScrollView) { Heard.tell("offset", Double(list.contentOffset.y)) }
    func scrollViewDidScrollToTop(_ list: UIScrollView) { Heard.tell("top", true) }

    func navigationController(_ pages: UINavigationController, didShow page: UIViewController, animated: Bool) {
        Heard.tell("pages", pages.viewControllers.count)
    }

    private let places = CLLocationManager()

    func askWhere() {
        places.delegate = self
        places.requestWhenInUseAuthorization()
        places.requestLocation()
    }

    func locationManager(_ manager: CLLocationManager, didUpdateLocations all: [CLLocation]) {
        guard let place = all.last?.coordinate else { return }
        Heard.tell("place", [place.latitude, place.longitude])
    }

    func locationManager(_ manager: CLLocationManager, didFailWithError error: Error) { Heard.tell("place", "\(error)") }
}

/// Black, without the clock and, after a moment, without the bar of iOS, as a film or a game is.
final class Dark: UIViewController {
    override var prefersStatusBarHidden: Bool { return true }
    override var prefersHomeIndicatorAutoHidden: Bool { return true }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
    }
}

final class Page: UIViewController, UITextFieldDelegate, WKScriptMessageHandler, ASWebAuthenticationPresentationContextProviding {
    private let field = UITextField()
    private let pad = Pad()
    private let list = UIScrollView()
    private var web: WKWebView?
    private var link: CADisplayLink?
    private var drawn = 0
    private var looks = 0
    private var since = CACurrentMediaTime()

    // An app that names upright positions only stays upright, until it turns itself in code.
    private var ways: UIInterfaceOrientationMask = {
        let named = Bundle.main.object(forInfoDictionaryKey: "UISupportedInterfaceOrientations") as? [String] ?? []
        return named.contains { $0.contains("Landscape") } ? .allButUpsideDown : .portrait
    }()

    override var supportedInterfaceOrientations: UIInterfaceOrientationMask { return ways }

    /// As a game does that has only one position, however the phone is held. The corners do nothing any more: what they open
    /// would lie over the pad.
    private func lie(_ only: UIInterfaceOrientationMask) {
        ways = only
        pad.left = {}
        pad.right = {}
        setNeedsUpdateOfSupportedInterfaceOrientations()
        view.window?.windowScene?.requestGeometryUpdate(.iOS(interfaceOrientations: only)) { Heard.tell("lies not", "\($0)") }
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .white
        field.placeholder = "type here"
        field.font = UIFont.systemFont(ofSize: 20)
        field.borderStyle = .roundedRect
        field.autocorrectionType = .no
        field.autocapitalizationType = .none
        field.spellCheckingType = .no
        field.addTarget(self, action: #selector(typed), for: .editingChanged)
        field.addTarget(self, action: #selector(begun), for: .editingDidBegin)
        view.addSubview(pad)
        view.addSubview(field)
        field.delegate = self
        pad.left = { [weak self] in self?.move() }
        pad.right = { [weak self] in self?.browse() }
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(keyboard(_:)), name: UIResponder.keyboardDidShowNotification, object: nil)
        center.addObserver(self, selector: #selector(keyboard(_:)), name: UIResponder.keyboardDidHideNotification, object: nil)
        center.addObserver(self, selector: #selector(front(_:)), name: UIApplication.didBecomeActiveNotification, object: nil)
        center.addObserver(self, selector: #selector(front(_:)), name: UIApplication.didEnterBackgroundNotification, object: nil)
        center.addObserver(self, selector: #selector(covered), name: UIApplication.willResignActiveNotification, object: nil)
        Timer.scheduledTimer(timeInterval: 0.1, target: self, selector: #selector(leave), userInfo: nil, repeats: true)
    }

    @objc private func front(_ note: Notification) {
        Heard.tell(note.name == UIApplication.didBecomeActiveNotification ? "front" : "away", true)
    }

    /// Something of iOS stands over the app, or it goes away.
    @objc private func covered() { Heard.tell("covered", true) }

    @objc private func leave() {
        let path = NSHomeDirectory() + "/Documents/do"
        guard let way = try? String(contentsOfFile: path, encoding: .utf8) else { return }
        try? FileManager.default.removeItem(atPath: path)
        guard let page = URL(string: "https://example.org/") else { return }
        switch way {
        case "home":
            // No public way leads there. An app that uses this one is the worst case: it lives, and the home screen is in front.
            UIApplication.shared.perform(NSSelectorFromString("suspend"))
        case "share":
            let sheet = UIActivityViewController(activityItems: ["A page", page], applicationActivities: nil)
            present(sheet, animated: true) { Heard.tell("sheet", way) }
        case "page":
            show(SFSafariViewController(url: page), way)
        case "open-file":
            show(UIDocumentPickerViewController(forOpeningContentTypes: [UTType.item]), way)
        case "save-file":
            let file = FileManager.default.temporaryDirectory.appendingPathComponent("a file.txt")
            try? Data("hello".utf8).write(to: file)
            show(UIDocumentPickerViewController(forExporting: [file]), way)
        case "photo":
            show(PHPickerViewController(configuration: PHPickerConfiguration()), way)
        case "contact":
            show(CNContactPickerViewController(), way)
        case "colour":
            show(UIColorPickerViewController(), way)
        case "font":
            show(UIFontPickerViewController(), way)
        case "look-up":
            show(UIReferenceLibraryViewController(term: "example"), way)
        case "print":
            let print = UIPrintInteractionController.shared
            print.printingItem = UIImage(systemName: "star")
            print.present(animated: true) { _, _, _ in }
            Heard.tell("sheet", way)
        case "sign-in":
            signIn = ASWebAuthenticationSession(url: page, callbackURLScheme: "probe") { _, _ in }
            signIn?.presentationContextProvider = self
            Heard.tell("sheet", signIn?.start() ?? false)
        case "words":
            // Two fingers' width of text that nobody can change. A double tap on a word opens the menu of iOS.
            let words = UITextView(frame: pad.frame)
            words.font = UIFont.systemFont(ofSize: 40)
            words.isEditable = false
            words.text = "\n\nexample example example example"
            view.addSubview(words)
            Heard.tell("sheet", way)
        case "portrait": lie(.portrait)
        case "landscape-left": lie(.landscapeLeft)
        case "landscape-right": lie(.landscapeRight)
        case "as-held": lie(.allButUpsideDown)
        case "drawers":
            for side in [UIRectEdge.left, UIRectEdge.right] {
                let finger = UIScreenEdgePanGestureRecognizer(target: rows, action: #selector(Rows.drawer(_:)))
                finger.edges = side
                view.addGestureRecognizer(finger)
            }
            let handle = UIView(frame: CGRect(x: view.bounds.midX - 60, y: view.bounds.maxY - 54, width: 120, height: 44))
            handle.backgroundColor = .systemPink
            handle.addGestureRecognizer(UIPanGestureRecognizer(target: rows, action: #selector(Rows.handle(_:))))
            view.addSubview(handle)
            Heard.tell("sheet", way)
        case "side-buttons":
            for side in 0...1 {
                let button = UIButton(frame: CGRect(x: side == 0 ? 0 : view.bounds.width - 44, y: view.bounds.midY - 30, width: 44, height: 60))
                button.backgroundColor = .systemPink
                button.tag = side
                button.addTarget(rows, action: #selector(Rows.pressed(_:)), for: .touchUpInside)
                view.addSubview(button)
            }
            Heard.tell("sheet", way)
        case "slider":
            let slider = UISlider(frame: CGRect(x: 0, y: view.bounds.midY, width: view.bounds.width, height: 44))
            slider.addTarget(rows, action: #selector(Rows.slid(_:)), for: .valueChanged)
            view.addSubview(slider)
            Heard.tell("sheet", way)
        case "tabs":
            let tabs = UITabBarController()
            tabs.viewControllers = ["star", "heart", "house", "gear"].map { name in
                let page = UIViewController()
                page.view.backgroundColor = .systemTeal
                page.tabBarItem = UITabBarItem(title: name, image: UIImage(systemName: name), tag: 0)
                return page
            }
            tabs.delegate = rows
            tabs.modalPresentationStyle = .fullScreen
            present(tabs, animated: false) { Heard.tell("sheet", way) }
        case "map-edge":
            let map = MKMapView(frame: view.bounds)
            view.addSubview(map)
            DispatchQueue.main.asyncAfter(deadline: .now() + 2) {
                map.delegate = self.rows
                Heard.tell("region", [map.region.center.latitude, map.region.center.longitude])
                Heard.tell("sheet", way)
            }
        case "place":
            rows.askWhere()
        case "may-notify":
            UNUserNotificationCenter.current().requestAuthorization(options: [.alert]) { may, _ in Heard.tell("may-notify", may) }
        case "map":
            let map = MKMapView(frame: view.bounds)
            view.addSubview(map)
            DispatchQueue.main.asyncAfter(deadline: .now() + 3) {
                Heard.tell("map", [map.region.center.latitude, map.region.center.longitude, TimeZone.current.identifier] as [Any])
            }
        case "list":
            let list = UITableView(frame: view.bounds)
            list.dataSource = rows
            list.delegate = rows
            view.addSubview(list)
            Heard.tell("sheet", way)
        case "dark":
            let page = Dark()
            page.modalPresentationStyle = .fullScreen
            show(page, way)
        case "pages", "pages-edge":
            let first = UIViewController(), second = UIViewController()
            first.view.backgroundColor = .systemTeal
            second.view.backgroundColor = .systemOrange
            let pages = UINavigationController(rootViewController: first)
            pages.modalPresentationStyle = .fullScreen
            present(pages, animated: false) {
                pages.pushViewController(second, animated: false)
                pages.delegate = self.rows
                // Since iOS 26 a finger over the page goes back too. An app can switch that off.
                let over = "interactiveContentPopGestureRecognizer"
                if way == "pages-edge", pages.responds(to: NSSelectorFromString(over)) {
                    (pages.value(forKey: over) as? UIGestureRecognizer)?.isEnabled = false
                }
                Heard.tell("sheet", way)
            }
        case "web-link":
            let web = WKWebView(frame: pad.frame)
            view.addSubview(web)
            web.loadHTMLString("<meta name=viewport content='width=device-width'><br><br><a style='font-size:60px' href='https://example.org/'>example</a>", baseURL: nil)
            Heard.tell("sheet", way)
        default:
            guard let link = URL(string: way) else { return }
            UIApplication.shared.open(link, options: [:]) { opened in Heard.tell("opened", opened) }
        }
    }

    private let rows = Rows()
    private var signIn: ASWebAuthenticationSession?

    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor { return view.window ?? ASPresentationAnchor() }

    private func show(_ page: UIViewController, _ way: String) {
        present(page, animated: true) { Heard.tell("sheet", way) }
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        CADisplayLink(target: self, selector: #selector(shown(_:))).add(to: .main, forMode: .common)
    }

    /// The second one is after the first picture.
    @objc private func shown(_ link: CADisplayLink) {
        looks += 1
        guard looks == 2 else { return }
        link.invalidate()
        Heard.tell("drawn", true)
    }

    func textFieldShouldReturn(_ textField: UITextField) -> Bool {
        Heard.tell("enter", true)
        return false
    }

    /// Many apps are pages of the web, and there a keyboard goes another way than into a field of UIKit.
    private func browse() {
        guard web == nil else { return }
        let settings = WKWebViewConfiguration()
        settings.userContentController.add(self, name: "heard")
        let web = WKWebView(frame: pad.frame, configuration: settings)
        view.addSubview(web)
        self.web = web
        web.loadHTMLString("""
            <meta name="viewport" content="width=device-width">
            <textarea id="t" autocapitalize="none" autocorrect="off" spellcheck="false"
              style="position:absolute;left:5%;top:20px;width:90%;height:100px;font-size:20px"></textarea>
            <script>
              const tell = (what, v) => webkit.messageHandlers.heard.postMessage([what, v]);
              t.onfocus = () => tell("web_focus", true);
              t.oninput = () => tell("web_text", t.value);
              t.onkeydown = (e) => tell("web_key", e.key);
              onload = () => tell("web", true);
            </script>
            """, baseURL: nil)
    }

    func userContentController(_ all: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let said = message.body as? [Any], said.count == 2, let what = said[0] as? String else { return }
        // Where its field is, which only we know here.
        let size = view.bounds.size
        Heard.tell(what, what == "web" ? [0.5, Double((pad.frame.minY + 70) / size.height)] : said[1])
    }

    private func move() {
        guard link == nil else { return }
        let colours: [UIColor] = [.systemTeal, .systemOrange, .systemGray5, .systemPink, .systemGreen]
        for row in 0..<60 {
            let label = UILabel(frame: CGRect(x: 12, y: row * 84 + 6, width: 378, height: 72))
            label.text = "  Row \(row)  The quick brown fox jumps over the lazy dog"
            label.numberOfLines = 2
            label.backgroundColor = colours[row % colours.count]
            list.addSubview(label)
        }
        list.contentSize = CGSize(width: 402, height: 60 * 84)
        list.frame = pad.frame
        view.addSubview(list)
        let link = CADisplayLink(target: self, selector: #selector(step(_:)))
        link.add(to: .main, forMode: .common)
        self.link = link
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let size = view.bounds.size
        let safe = view.safeAreaInsets
        field.frame = CGRect(x: 20 + safe.left, y: safe.top + 10, width: size.width - 40 - safe.left - safe.right, height: 44)
        let top = field.frame.maxY + 10
        pad.frame = CGRect(x: 0, y: top, width: size.width, height: size.height - top)
        list.frame = pad.frame
        Heard.tell("size", [Double(size.width), Double(size.height)])
        Heard.tell("field", [Double(field.frame.midX / size.width), Double(field.frame.midY / size.height)])
    }

    @objc private func typed() { Heard.tell("text", field.text ?? "") }

    @objc private func begun() { Heard.tell("focus", true) }

    @objc private func keyboard(_ note: Notification) {
        let end = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect
        let shown = note.name == UIResponder.keyboardDidShowNotification
        Heard.tell("keyboard", shown ? Double(end?.height ?? 0) : 0)
    }

    @objc private func step(_ link: CADisplayLink) {
        // Down and up again, 600 points a second, as a thumb would.
        let most = Double(list.contentSize.height - list.bounds.height)
        let way = (link.timestamp * 600).truncatingRemainder(dividingBy: most * 2)
        list.contentOffset = CGPoint(x: 0, y: way < most ? way : most * 2 - way)
        drawn += 1
        let now = CACurrentMediaTime()
        if now - since >= 1 {
            Heard.tell("fps", (Double(drawn) / (now - since)).rounded())
            drawn = 0
            since = now
        }
    }
}

@main
final class Program: UIResponder, UIApplicationDelegate {
    var window: UIWindow?

    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?
    ) -> Bool {
        let window = UIWindow(frame: UIScreen.main.bounds)
        window.rootViewController = Page()
        window.makeKeyAndVisible()
        self.window = window
        watchTheMainThread()
        Heard.tell("keychain", keychain())
        return true
    }

    /// A link that somebody has opened.
    func application(_ app: UIApplication, open url: URL, options: [UIApplication.OpenURLOptionsKey: Any] = [:]) -> Bool {
        Heard.tell("link", url.absoluteString)
        return true
    }

    /// iOS asks this and not the Info.plist when an app has it. So an app can turn itself without naming it anywhere.
    func application(_ application: UIApplication, supportedInterfaceOrientationsFor window: UIWindow?) -> UIInterfaceOrientationMask {
        return .allButUpsideDown
    }
}
