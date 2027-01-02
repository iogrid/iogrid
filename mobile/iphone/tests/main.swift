// Tests of what needs no iPhone. scripts/build.sh builds them together with the files they test and runs them on the Mac.

import Foundation
import NetworkExtension

var failures = 0

func check(_ what: String, _ isTrue: Bool) {
    print(isTrue ? "ok    \(what)" : "FAIL  \(what)")
    if !isTrue { failures += 1 }
}

// ── Places ──

let zurich = Place(id: "ch-zurich")
check("a known place has its city, country and point", zurich.city == "Zurich" && zurich.country == "CH" && zurich.point != nil)
let young = Place(id: "pt-vila-nova")
check("a place that is younger than the app has a name, a flag and no point", young.name == "Vila Nova" && young.flag == "🇵🇹" && young.point == nil)
check("a country alone has its own name", Place(id: "ch-").name == Place(id: "ch-zurich").countryName)
let dubai = Point(latitude: 25.3, longitude: 55.3)
check("Dubai to Zurich is about 4,760 km", abs(dubai.distance(to: zurich.point!) - 4760) < 30)
check("the way to where one is is 0", dubai.distance(to: dubai) < 1)
check("every hub is a known place", Place.hubs.allSatisfy { Place.known[$0] != nil })

// ── Orders ──

let order = Order(place: "ch-zurich", shield: .ads, customer: "2", privateKey: "3", publicKey: "4")
var older = order
older.place = "fr-paris"
check("an order survives the way to the tunnel", Order(text: order.text) == order)
check("the values of this start come before the saved ones", Order.choose(options: [Order.key: order.text], saved: [Order.key: older.text]) == order)
check("without them the saved ones count", Order.choose(options: ["is-on-demand": 1], saved: [Order.key: older.text]) == older)
check("what the first version of the app saved is no order", Order.choose(options: nil, saved: ["peerPublicKey": "x"]) == nil)
var hidden = order
hidden.isDisguised = true
check("the disguise is a new order, and the tunnel hears of it", hidden != order && Order(text: hidden.text) == hidden)
var numbered = order
numbered.account = "1"
check("an order of version 2.1 is one without a word about it", Order(text: #"{"place":"ch-zurich","shield":"ads","account":"1","customer":"2","privateKey":"3","publicKey":"4"}"#) == numbered)
var keyed = order
keyed.deviceKey = "iog_secret"
check("the key is not in the text, which lies in the settings of iOS", !keyed.text.contains("iog_secret") && Order(text: keyed.text) == order)
check("it goes with the start", Order.choose(options: keyed.options, saved: [Order.key: older.text]) == keyed)
check("a start without the app finds the one that the tunnel has kept", order.with(kept: keyed.kept) == keyed)
var another = order
another.customer = "9"
check("but not for somebody else, and not beside an old number", another.with(kept: keyed.kept) == another && numbered.with(kept: keyed.kept) == numbered)
check("without one there is nothing to keep", order.kept == nil && order.with(kept: nil) == order && order.with(kept: "2") == order)
let told = try JSONDecoder().decode(Message.self, from: JSONEncoder().encode(Message.go(order, deviceKey: "iog_secret")))
if case .go(let heard, let key) = told { check("the tunnel hears the order and the key", heard == order && key == "iog_secret") } else { check("the tunnel hears the order and the key", false) }

check("whoever has not signed in does not connect", !order.isAllowed && keyed.isAllowed)
check("an old number of which the order says no end goes on", numbered.isAllowed && numbered.pass == "1")
numbered.until = Date.now + 60
check("and so does a paid month", numbered.isAllowed && Order(text: numbered.text)?.until != nil)
numbered.until = Date.now - 60
check("until it is over", !numbered.isAllowed)
numbered.deviceKey = "iog_secret"
check("whoever has a key never goes back to the number", numbered.isAllowed && numbered.pass == "iog_secret")

// ── Whether the VPN is on, as the widgets say it ──

func number(_ address: String) -> UInt32 { UInt32(bigEndian: inet_addr(address)) }
check("the widget knows the tunnel to a place and the one to a home", ["10.66.0.2", "10.66.255.1", "198.18.111.2"].allSatisfy { Sight.isOurs(number($0)) })
check("and no other network", ["10.67.0.2", "10.6.6.2", "192.168.1.66", "198.18.0.1", "198.18.111.3"].allSatisfy { !Sight.isOurs(number($0)) })
let look = Date(timeIntervalSince1970: 0)
let (sure, doubt) = (Sight.ahead(isOn: true, from: look).first, Sight.ahead(isOn: true, from: look).last)
check("a card says it for half an hour at most", sure?.sight == .on && doubt?.sight == .unsure && doubt?.at == look.addingTimeInterval(1800))
check("and then no longer", Sight.on.word == "Protected" && Sight.unsure.word == "ioGrid" && Sight.unsure.sign != Sight.on.sign)
check("a card that says off stays so", Sight.ahead(isOn: false, from: look).allSatisfy { $0.sight == .off })

// ── The end of the tunnel ──

check("whoever has switched it off gets no notification", Ending.words(.userInitiated) == nil && Ending.words(.configurationRemoved) == nil)
check("another VPN is named", Ending.words(.superceded) == "Another VPN is on now.")
check("and every other end of iOS says what to do", [NEProviderStopReason.providerFailed, .connectionFailed, .appUpdate, .none].allSatisfy { Ending.words($0) == "Open ioGrid to switch it on again." })
check("our server's end has its reason", Ending.words(.usedUp) == "Your GRID is used up." && Ending.words(.signInFirst) == "Your paid month is over. Open ioGrid to go on.")
do {
    final class Tunnel: @unchecked Sendable { var looks = 0, told: [Int] = [] }
    /// How often the tunnel was still there, and when the widgets were told. It goes after so many looks.
    func end(after: Int) -> Tunnel {
        let tunnel = Tunnel(), done = DispatchSemaphore(value: 0)
        Task.detached {
            await Ending.tell(while: { tunnel.looks += 1; return tunnel.looks <= after }) { tunnel.told.append(tunnel.looks) }
            done.signal()
        }
        done.wait()
        return tunnel
    }
    check("the widgets look again when the tunnel has gone, and not before", end(after: 3).told.first.map { $0 > 3 } ?? false)
    check("they are told once, also when iOS does not take it back", end(after: .max).told.count == 1)
}

// ── Our server ──

let yes = """
{"session_id":"s","peer_public_key":"k","peer_endpoint":"203.0.113.7:51820","customer_inner_cidr":"10.66.1.2/32","inner_ip":"10.66.1.2","region":"ch-zurich"}
"""
let session = try Coordinator.read(Data(yes.utf8), status: 201)
check("the address of the phone has its length", session.address == "10.66.1.2/32" && session.place == "ch-zurich")

func problem(_ body: String, _ status: Int) -> Problem? {
    do { _ = try Coordinator.read(Data(body.utf8), status: status) } catch { return error as? Problem }
    return nil
}
check("503 because nobody is there", problem(#"{"code":"no_provider","message":"x"}"#, 503) == .nobodyThere)
check("503 because nobody is there, as the server said it before", problem(#"{"error":"no_peer_available","retry_after_sec":5}"#, 503) == .nobodyThere)
check("503 for a fault: the server has a problem", problem(#"{"code":"unavailable","message":"x"}"#, 503) == .serviceDown)
check("503 of what stands before the server: it has a problem", problem("no available server", 503) == .serviceDown)
check("401: somebody has signed this phone out", problem(#"{"code":"unauthenticated","message":"x"}"#, 401) == .signedOut)
check("402: nothing is left", problem(#"{"code":"balance_empty","message":"x","balance":{"available":"0","price_per_gb":"1000000000"}}"#, 402) == .usedUp)
check("403 because we have stopped the account", problem(#"{"code":"account_frozen","message":"x"}"#, 403) == .frozen)
check("an old number without a month signs in", problem(#"{"code":"quota_exceeded","message":"x"}"#, 429) == .signInFirst && problem(#"{"code":"network_stopped","message":"x"}"#, 403) == .signInFirst)
check("429 of what stands before the server: it has a problem", problem("{}", 429) == .serviceDown)
check("403 because we have stopped it", problem(#"{"code":"vpn_stopped","error":"We have stopped this VPN: spam"}"#, 403) == .stopped)
check("the tunnel goes off where it cannot help, and waits where another computer may come", [.usedUp, .signedOut, .frozen, .signInFirst].allSatisfy { (one: Problem) in one.isFinal } && [.nobodyThere, .noAnswer, .offline, .serviceDown, .silent].allSatisfy { (one: Problem) in !one.isFinal })
check("any other 403: the server has a problem", problem(#"{"code":"forbidden"}"#, 403) == .serviceDown)
check("500: the server has a problem", problem("", 500) == .serviceDown)
check("201 without a way: nobody is there", problem(yes.replacingOccurrences(of: "203.0.113.7:51820", with: ""), 201) == .nobodyThere)
check("a problem of the tunnel arrives in the app", Problem(NSError(domain: Problem.errorDomain, code: Problem.noAnswer.rawValue)) == .noAnswer)
check("without internet one is offline", Problem(URLError(.notConnectedToInternet)) == .offline)

// ── Our server by its address ──

let raw = Direct.read(Data("HTTP/1.0 503 Service Unavailable\r\nContent-Type: application/json\r\n\r\n{\"a\":1}".utf8))
check("an answer has its number and its body", raw?.1 == 503 && raw?.0 == Data("{\"a\":1}".utf8))
check("half an answer is none", Direct.read(Data("HTTP/1.0 200 OK\r\nContent-".utf8)) == nil)
let addresses = Direct.addresses(of: "api.iogrid.org")
if let address = addresses.first {
    final class Box: @unchecked Sendable { var answer: (Data, Int)? }
    let box = Box()
    let done = DispatchSemaphore(value: 0)
    Task.detached {
        do { box.answer = try await Direct.ask(URLRequest(url: Coordinator.base.appending(path: "v1/vpn/regions")), at: address) } catch { print("      \(error)") }
        done.signal()
    }
    done.wait()
    check("our server answers by its address", box.answer?.1 == 200 && (box.answer.map { String(decoding: $0.0, as: UTF8.self).contains("regions") } ?? false))
} else { print("not run: our server by its address (no internet here)") }

do {
    // An address of the documentation: nobody is there, and nothing comes back.
    let begun = Date.now
    let done = DispatchSemaphore(value: 0)
    let call = Task.detached { _ = try? await Direct.ask(URLRequest(url: Coordinator.base), at: "203.0.113.9"); done.signal() }
    Thread.sleep(forTimeInterval: 0.3)
    call.cancel()
    let hasEnded = done.wait(timeout: .now() + 5) == .success
    check("a question that nobody waits for any more ends at once", hasEnded && Date.now.timeIntervalSince(begun) < 2)
}

// ── GRID ──

let some = try JSONDecoder().decode(Balance.self, from: Data(#"{"available":"1284500000000","reserved":"0","frozen":false,"lines":[{"id":7,"at":"2026-12-30T18:02:11.123456Z","kind":"topup","amount":"100000000000","topup":"x"},{"id":6,"at":"2026-12-30T18:02:11Z","kind":"build","amount":"-4750000001","ai":true}]}"#.utf8))
check("a balance is read to the last digit", some.available.nano == 1_284_500_000_000 && some.lines[1].amount.nano == -4_750_000_001)
check("an amount is cut and not rounded", Amount(nano: 1_999_999_999).text().hasPrefix("1") && Amount(nano: 1_999_999_999).text().hasSuffix("99"))
check("a line has its day, with and without parts of a second", some.lines.allSatisfy { $0.date != nil })
check("a line says what it was", String(localized: some.lines[0].title) == "Bought with Ping" && String(localized: some.lines[1].title) == "Answers of AI")
let shop = try JSONDecoder().decode(Shop.self, from: Data(#"{"sells":true,"broken":false,"unit":"1000000000","unit_price":10,"currency":"USD","unit_minutes":1,"min_units":10,"max_units":200,"label":"x","test":true,"topups":[{"id":"a","units":25,"amount":"25000000000","price":250,"currency":"USD","state":"waiting","added":"0","taken_back":"0","pay_at":"https://pay.example/x","created_at":"2026-12-30T18:02:11Z"}]}"#.utf8))
check("the amounts to buy are the ones that are sold", shop.amounts == [25, 50, 100])
check("the price of 25 GRID is 2.50", shop.price(of: 25).contains("2") && shop.price(of: 25).contains("50"))
check("an order that is not paid is open", shop.topups[0].isOpen && shop.topups[0].pay_at != nil)

// ── Who may connect ──

let phone = Device(id: "1", key: "iog_secret", customer_id: "2"), soon = Date.now + 60
check("a month that was paid before the sign-in goes on", Who.now(nil, paid: soon) == .number(until: soon))
check("until it is over", Who.now(nil, paid: Date.now - 1) == .nobody && Who.now(nil, paid: nil) == .nobody)
check("without an answer nobody reads that they have to sign in", !Who.isKnown(false, after: .offline) && !Who.isKnown(false, after: .serviceDown))
check("with one they do", Who.isKnown(false, after: .signInFirst) && Who.isKnown(false, after: nil) && Who.isKnown(true, after: .offline))
check("the app asks for the notification after the first hour with the VPN", !Asking.isTime(since: nil) && !Asking.isTime(since: Date.now - 3500) && Asking.isTime(since: Date.now - 3700))
check("an iPhone with a key never goes back to its number", Who.now(phone, paid: soon) == .device(phone) && Who.now(phone, paid: nil) == .device(phone))
check("the device has the name that iOS says, and never none", Device.name(" iPhone \n") == "iPhone" && Device.name("") == "iPhone" && Device.name(String(repeating: "x", count: 99)).count == 60)

func left(_ nano: Int64) -> Left { Left(available: Amount(nano: nano), price_per_gb: Amount(nano: 1_000_000_000)) }
check("less than a hundredth of a GB is nothing, as for our server", left(9_999_999).isUsedUp && left(0).isUsedUp && !left(10_000_000).isUsedUp)

check("an address is one", ["a@b", "Ann.Lee+x@example.org"].allSatisfy(Asked.isAddress))
check("anything else is none", ["", "ann", "@example.org", "ann@", "ann lee@example.org", "a@b@c"].allSatisfy { !Asked.isAddress($0) })
check("the digits count for ten minutes, also when the app was closed", Asked(address: "a@b", secret: "", at: Date.now - 590).isGood && !Asked(address: "a@b", secret: "", at: Date.now - 601).isGood)
let asked = Asked(address: "a@b", secret: "s")
check("the phone keeps whom it has asked", try JSONDecoder().decode(Asked.self, from: JSONEncoder().encode(asked)) == asked)

// ── What our server answers ──

// The real answers, kept by the walk web/tests/journey/iphone-app-buys.journey.ts: it turns red when one gets another shape.
func answer<Answer: Decodable>(_ name: String) throws -> Answer {
    let file = URL(fileURLWithPath: CommandLine.arguments[1]).appendingPathComponent(name + ".json")
    return try JSONDecoder().decode(Answer.self, from: Data(contentsOf: file))
}

let signedIn: Session = try answer("session")
check("a session has its two tokens and its end", signedIn.access_token == "a.token" && signedIn.refresh_token == "a.token" && Date(server: signedIn.access_token_expires_at) != nil)
let renewed: Session = try answer("session-renewed")
check("a renewed session is of the same person", renewed.user.id == signedIn.user.id && Date(server: renewed.access_token_expires_at) != nil)
var stale = signedIn
stale.access_token_expires_at = "2020-02-01T00:00:00.123456Z"
check("a session of long ago is renewed", !stale.isFresh)
let spaces: Workspaces = try answer("workspaces")
check("the wallet belongs to whoever has signed in", spaces.home(of: signedIn.user.id) != nil && spaces.workspaces?.last?.owner_user_id?.value == signedIn.user.id)
let two = try JSONDecoder().decode(Workspaces.self, from: Data(#"{"workspaces":[{"id":{"value":"a"},"owner_user_id":{"value":"me"}},{"id":{"value":"b"},"owner_user_id":{"value":"ann"}}]}"#.utf8))
check("an invitation moves nobody out of the own one", two.home(of: "me") == "a" && two.home(of: "ann") == "b" && two.home(of: "ben") == "a")
check("without a workspace there is no wallet", try JSONDecoder().decode(Workspaces.self, from: Data("{}".utf8)).home(of: "me") == nil)

let bought: Shop.Order = try answer("order")
check("an order is open, and Ping has a page for it", bought.isOpen && bought.pay_at?.scheme == "https")
check("it is about 100 GRID", bought.amount == Amount(nano: 100_000_000_000))
let sale: Shop = try answer("shop")
check("GRID is sold, and nobody is charged there", sale.sells && !sale.broken && sale.test)
check("each amount of the app can be bought", sale.amounts == [25, 50, 100, 250])
check("the price of an order is the one that the shop shows", bought.price == 100 * sale.unit_price)
check("what is paid has arrived", sale.topups.map(\.state) == ["added"] && sale.topups.map(\.id) == [bought.id] && !sale.topups[0].isOpen)
let books: Balance = try answer("balance")
check("2.5 GB were paid from the balance", books.available == Amount(nano: 39_500_000_000) && books.lines[0].amount == Amount(nano: -2_500_000_000))
check("a balance is not stopped", !books.frozen)
check("each line says when and what", books.lines.allSatisfy { $0.date != nil } && books.lines.map { String(localized: $0.title) } == ["The VPN", "A gift from ioGrid", "A month of the VPN", "Bought with Ping (test)"])

let given: Device = try answer("device")
check("the key of a device comes with whose it is", given.key == "a.token" && given.customer_id.count == 36 && given.owner == nil)
let purse: Purse = try answer("purse")
check("the first GRID are there, and a GB costs one", purse.gift == "given" && purse.frozen != true && purse.left == Left(available: Amount(nano: 42_000_000_000), price_per_gb: Amount(nano: 1_000_000_000)))
let plan: Plan = try answer("plan")
check("the tunnel reads the same with its key", plan.balance == purse.left && plan.until == nil)
let paid: Plan = try answer("plan-paid")
check("a month of an old number has an end, and no balance", paid.until != nil && paid.balance == nil)
let over: Coordinator.State = try answer("state")
check("a connection that has ended says why, and that nothing is left", over.problem == .usedUp && over.balance?.isUsedUp == true)
check("without a word it has not", try JSONDecoder().decode(Coordinator.State.self, from: Data(#"{"session_id":"s","ended":"something_new"}"#.utf8)).problem == nil)

struct Said: Decodable { let status: Int, answer: Refusal.Word }
let noes: [String: Said] = try answer("refusals")
let words: [(String, Refusal.Step, String)] = [
    ("no_address", .address, "That is not an e-mail address."),
    ("too_many_codes", .address, "Too many tries. Please wait an hour."),
    ("wrong_code", .code, "That is not the code. Look at the newest mail."),
    ("old_code", .code, "This code is too old. Ask for a new one."),
    ("too_many_tries", .code, "Too many wrong tries. Ask for a new code."),
    ("not_invited", .code, "Only invited people can sign in for now, and this address is not invited yet."),
    ("signed_out", .inside, "Please sign in again."),
    ("not_hers", .inside, "Only an owner of this balance can do that."),
    ("not_that_many", .inside, "You cannot buy this right now. You have paid nothing."),
    ("too_many_topups", .inside, "Too many purchases are not finished. Please try again in an hour."),
    ("frozen", .inside, "Your GRID cannot be used right now. Write to us, and we tell you why."),
    ("no_ping", .inside, "ioGrid does not answer right now. Nothing is lost."),
]
for (name, step, says) in words {
    check("\(name): \(says)", noes[name].map { Refusal(status: $0.status, code: $0.answer.code).words(at: step) } == says)
}
let outside: [String: Said] = try answer("refusals-vpn")
let problems: [(String, Problem)] = [("no_computer", .nobodyThere), ("used_up", .usedUp), ("account_stopped", .frozen), ("key_ended", .signedOut)]
for (name, means) in problems {
    let said = outside[name], code = said?.answer.code ?? ""
    check("\(name): \(means.title)", problem("{\"code\":\"\(code)\"}", said?.status ?? 0) == means)
}
check("no other no is kept", noes.count == words.count && outside.count == problems.count)

// ── Does somebody answer? ──

func counters(_ received: Int, _ sent: Int, _ handshake: Date) -> Counters {
    Counters("rx_bytes=\(received)\ntx_bytes=\(sent)\nlast_handshake_time_sec=\(Int(handshake.timeIntervalSince1970))\nlast_handshake_time_nsec=0\n")
}
let start = Date(timeIntervalSince1970: 1_800_000_000)
check("no handshake yet is none", Counters("last_handshake_time_sec=0\nrx_bytes=1\n").handshake == nil)
func at(_ seconds: Int) -> Date { start.addingTimeInterval(Double(seconds)) }
var pulse = Pulse()
check("quiet is not lost", (0..<60).allSatisfy { !pulse.isLost(counters(1000, 1000, start), at: at($0 * 5)) })
pulse = Pulse()
check("empty words that nobody answers are no loss", (0..<60).allSatisfy { !pulse.isLost(counters(1000, 1000 + $0 / 5 * 32, start), at: at($0 * 5)) })
pulse = Pulse()
check("answers keep it alive", (1..<60).allSatisfy { !pulse.isLost(counters($0 * 1000, $0 * 1000, at($0 * 5)), at: at($0 * 5)) })
let lostAt = (1..<20).first { pulse.isLost(counters(59_000, 59_000 + $0 * 148, at(295)), at: at(295 + $0 * 5)) }
check("20 seconds of questions without an answer are enough", lostAt == 5)
pulse = Pulse()
_ = pulse.isLost(counters(59_000, 59_000, at(295)), at: at(295))
let deafAt = (1..<20).first { pulse.isLost(counters(59_000 + $0 * 148, 59_000 + $0 * 500, at(295)), at: at(295 + $0 * 5)) }
check("a computer that only begins anew does not answer", deafAt == 5)
pulse = Pulse()
_ = pulse.isLost(counters(1000, 1000, start), at: start)
_ = pulse.isLost(counters(1000, 2000, start), at: at(5))
check("a phone that has slept begins to count anew", !pulse.isLost(counters(1000, 3000, start), at: at(4000)) && !pulse.isLost(counters(1000, 4000, start), at: at(4005)))
check("another computer begins to count anew", !pulse.isLost(counters(92, 148, at(4030)), at: at(4010)))

// ── Somebody's home as a place ──

let german = Place.home(in: "DE")
check("a home is a place of its country", german.id == "de-home" && german.isHome && german.country == "DE" && german.point == nil)
check("its label is Home, and one is in the country", german.name == "Home" && german.spoken == german.countryName)
check("a city is no home", !zurich.isHome && zurich.spoken == zurich.name)
let now = #"{"regions":[{"region":"ch-zurich","healthy_providers":2},{"region":"jp-tokyo","healthy_providers":0}]"#
check("a server that says nothing of homes: there are none to see", try Coordinator.places(in: Data((now + "}").utf8)) == [zurich: 2])
check("homes stand in the list beside the cities", try Coordinator.places(in: Data((now + #","homes":["de","tr"]}"#).utf8)) == [zurich: 2, german: 1, .home(in: "tr"): 1])
check("nobody shares right now", try Coordinator.places(in: Data((now + #","homes":[]}"#).utf8)) == [zurich: 2])

func home(_ body: String, _ status: Int) -> Result<Coordinator.Home, Error> { Result { try Coordinator.readHome(Data(body.utf8), status: status) } }
func homeProblem(_ body: String, _ status: Int) -> Problem? {
    if case .failure(let error) = home(body, status) { error as? Problem } else { nil }
}
let invited = #"{"session_id":"s","credential":"c","region":"de","expires_at":"2027-01-03T00:00:00Z","quota_state":"ok","your_address":"203.0.113.9"}"#
check("the way to a home is a word for our server", try home(invited, 201).get() == Coordinator.Home(id: "s", credential: "c", country: "de", balance: nil))
check("no home in this country: nobody is there", homeProblem(#"{"code":"no_provider"}"#, 503) == .nobodyThere)
check("no homes at the VPN any more: nobody is there", homeProblem("404 page not found", 404) == .nobodyThere && homeProblem("", 405) == .nobodyThere)
check("an empty balance and a stop count at a home too", homeProblem(#"{"code":"balance_empty"}"#, 402) == .usedUp && homeProblem(#"{"code":"vpn_stopped"}"#, 403) == .stopped)
check("a fault stays one", homeProblem("", 500) == .serviceDown && homeProblem("{}", 201) == .nobodyThere)
check("a home that has not greeted yet", Counters(received: 1, sent: 2, handshake: 0) == Counters("rx_bytes=1\ntx_bytes=2\n"))
check("a home that has", Counters(received: 1, sent: 2, handshake: 1_800_000_000).handshake == start)
check("a name server is asked encrypted, also when nothing is blocked", Shield.allCases.allSatisfy { $0.encrypted.scheme == "https" && $0.encrypted.path == "/dns-query" })
check("nothing blocked and something blocked are asked at different ones", Set(Shield.allCases.map(\.encrypted)).count == Shield.allCases.count)

// ── What a website sees ──

let trace = "fl=1\nh=1.1.1.1\nip=203.0.113.7\nts=1\nvisit_scheme=https\nloc=CH\ntls=TLSv1.3\n"
check("the address and the country are read", Seen(trace, delay: 46) == Seen(address: "203.0.113.7", country: "CH", delay: 46))
check("another answer is none", Seen("<html>", delay: nil) == nil)

// ── Extra privacy: through two countries ──

let near = ["it-milan", "de-frankfurt", "jp-tokyo", "ch-zurich", "sg-singapore", "zz-nowhere"].map(Place.init(id:))
let muscat = Point(latitude: 23.6, longitude: 58.6)
check("in at large crossings near the phone, the nearest first", Array(Place.entries(among: near, to: Place(id: "us-ohio"), from: muscat).map(\.id).prefix(4)) == ["it-milan", "de-frankfurt", "sg-singapore", "jp-tokyo"])
check("then those that nobody has seen lately", Place.entries(among: near, to: Place(id: "us-ohio"), from: muscat).map(\.id).suffix(2) == ["se-stockholm", "fr-paris"])
check("also before the first list has come", Place.entries(among: [], to: Place(id: "us-ohio"), from: muscat).count == 6)
check("never in the country where one goes out", !Place.entries(among: near, to: Place(id: "it-milan"), from: muscat).contains { $0.country == "IT" })
check("without a clock that says where: near the place itself", Place.entries(among: near, to: Place(id: "kr-seoul"), from: nil).first?.id == "jp-tokyo")
var both = Order(place: "jp-tokyo", shield: .ads, customer: "c", privateKey: "a", publicKey: "b")
both.deviceKey = "iog_secret"
check("an order of before has no entry", Order(text: both.text)?.entry == nil && !both.text.contains("entry"))
both.entry = .init(places: ["it-milan"], privateKey: "x", publicKey: "y")
check("an order with two computers comes through", Order.choose(options: both.options, saved: nil) == both)
let first = both.into("it-milan", by: both.entry!)
check("the first computer gets a key of its own and no word of the second", first.place == "it-milan" && first.publicKey == "y" && first.privateKey == "x" && first.entry == nil)
check("with the same key of the device", first.pass == "iog_secret")

// ── The second key ──

let old = #"{"session_id":"s","peer_public_key":"k","peer_endpoint":"1.2.3.4:5","customer_inner_cidr":"10.66.0.2/32","region":"ch-zurich"}"#
check("a server without second keys is understood", try Coordinator.read(Data(old.utf8), status: 201).secondKey == nil)
if #available(iOS 26, macOS 26, *) {
    // The same numbers as in second_key.rs, closed there with another library.
    let phone = try SecondKey(seed: Data((0..<64).map { UInt8($0) }))
    let sealed = "C70WQJms+vvdOsiO0fyIPoKQP1KYJEsdWQH2H6TAqi5EB8PajtDdamAS78YAVkyiKsIov9PKXCW56XQ7UHUdTUfmloR10lB6+7EXZJrsr+iJLA+97gjJ7I71DeO/RKMfVnd+R2YQPPtSCdJBdTqIyZxmebimEeqi19Xh1HznNTZyNo5QfOhNnEPmxkQrlF7U52V3Gxr3aIb5xUJtNhVzTIK2MW8IlzoLKbKv4LCJYpLsqoozaotBMwNp1Z2iT9jzqvUAKJBELs3DSx+zjrp7pHWGFdq3r4CHchxhrS75I/iWkn/sP1uzzJdL7me9EQcMDFFYsWuKIvZM1ezum+r/Pu9cn9oPlvoK+1jXgmYzc+2TXo30sfemQh6rTYrd6cDR6aECzwKqvSot4z99T2mguomL4t6B/+fmZGPAS7r82j2b5hUAtsivLDkbRZHxCMbyMFzNLyahbA8UpyAVP158Y1T9bQcv23tI4366I+R4/iapeN3YQD2rSdcKgc4TIbLJ5j9H0u20ZP+Re7n261P7fY5McORE6h5hh7hUbOYApbsQeNzxIdwmFUFVrxnM5axdbROc9YA0R/8rSxNTHCzIUYPhSTCZBgNYAUZCDEUV8KQTPdzyFyRQW1eFiEvYr8SkpRYlkwgchH54avkwRYNy0Jbus+YkSWAClsAZY8O/SFlgVe2gpQUUWpODlh77CtBf4GPmzMWdl/fKh2ZPGwcmpOeEk2p+O+Y+g5zjNc0Bj7Y93vTo62TwSz1Rzr42fBJEqSxTw6T1T/vV+APZAYRPNhhZchaf6i/3LHbg24xq0wrzp3wtKRcfQgMWmGHq6ZpWjKXAf44nfkGVMLTraEOL4urz5g4Wc+/eZL2oQWN4w3Ha+NJEXz+C+Ob8KD7T7RIIAWd6psyPYMOyfV+jmLSVQKYyzXXA6/7gZoGt4kME1MchAVV3/+f6JlnloS1bAnUyiZlgAWNHPj4ncfJ8K3AQ9OdJ3G56rMEgbl0ovnF5a1oikFXZKrFyWFuemgOBlCB6SBLe3WO4Zvjs/0d5STpL4+79UEGlGfzEFWaXJN5goKj7xIiJb+a0JYEc3s6d2nnhqP9HM+d35O8WN5y2hlyK99lZqKrwI2EiA0nEjxs0H0ycCp7QikBELyDgXQZ+nZLcO8nr4uU2bznVl48cHM7ByQZ0VICFi2Z9E68BaDrcv8re45d3QNw/uAJCu1YpVul8rMba1Qmz91XN06IHgRPyduts1MSta0A1WR3PCv9y7VQfBtPCDrUTihZTvOSsdh8rFKxAEJYa6UnrXvtdHwyYao1g3FHuhkOJf0BkxzTX8b5fp1kmDfNTL6gL2MGW+ezuMVHx7OoTG6EhwLDQCHk0XaoW21BnPBNR/XdQD6M7nOob5mqMLj12+YLulcUH5hmUnsjMkqq+lBFoPQJaGWkeMixqiGcWBF+iPq6BC1z6uLE="
    let (theirs, mine) = (Data(repeating: 1, count: 32), Data(repeating: 2, count: 32))
    check("the phone opens what a computer has closed", phone.key(from: sealed, theirs: theirs, mine: mine)?.base64EncodedString() == "o6mF3MRxaptFd25agSrkuRc+asX9wlaFMbKjAGPcSL4=")
    check("other ends have another key", phone.key(from: sealed, theirs: mine, mine: theirs)?.base64EncodedString() != "o6mF3MRxaptFd25agSrkuRc+asX9wlaFMbKjAGPcSL4=")
    check("what is no answer opens nothing", phone.key(from: "bm90aGluZw==", theirs: theirs, mine: mine) == nil)
    check("the public half has 1184 bytes and is new each time", Data(base64Encoded: SecondKey()?.question ?? "")?.count == 1184 && SecondKey()?.question != SecondKey()?.question)
    print("the second key was tried with Apple's library")
} else { print("NOT TRIED here: ML-KEM needs iOS 26 or macOS 26") }

// ── Who one is ──

// The same pair as in billing-svc, TestRegisterConsumerAccount_DeterministicWorkspace.
check("the customer follows from the number, as at our server", Identity.customer(of: "1234567890123456") == "0da7d6fc-a82e-588b-98a0-fcc73b46fcfb")

print(failures == 0 ? "all good" : "\(failures) failed")
exit(failures == 0 ? 0 : 1)
