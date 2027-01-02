// Tests of what needs no iPhone. scripts/build.sh builds them together with the files they test and runs them on the Mac.

import Foundation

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

let order = Order(place: "ch-zurich", shield: .ads, account: "1", customer: "2", privateKey: "3", publicKey: "4")
var older = order
older.place = "fr-paris"
check("an order survives the way to the tunnel", Order(text: order.text) == order)
check("the values of this start come before the saved ones", Order.choose(options: [Order.key: order.text], saved: [Order.key: older.text]) == order)
check("without them the saved ones count", Order.choose(options: ["is-on-demand": 1], saved: [Order.key: older.text]) == older)
check("what the first version of the app saved is no order", Order.choose(options: nil, saved: ["peerPublicKey": "x"]) == nil)
var hidden = order
hidden.isDisguised = true
check("the disguise is a new order, and the tunnel hears of it", hidden != order && Order(text: hidden.text) == hidden)
check("an order of version 2.1 is one without a word about it", Order(text: #"{"place":"ch-zurich","shield":"ads","account":"1","customer":"2","privateKey":"3","publicKey":"4"}"#) == order)
let told = try JSONDecoder().decode(Message.self, from: JSONEncoder().encode(Message.go(order)))
if case .go(let heard) = told { check("the tunnel hears the order", heard == order) } else { check("the tunnel hears the order", false) }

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
check("429: the free share is used up", problem("{}", 429) == .shareUsed)
check("403 because we have stopped it", problem(#"{"code":"vpn_stopped","error":"We have stopped this VPN: spam"}"#, 403) == .stopped)
check("403 because no new free share is open from the network", problem(#"{"code":"network_stopped","message":"x"}"#, 403) == .networkStopped)
check("a paid month ends it, as it ends a share that is used up", Problem.networkStopped.endsWithAMonth && Problem.shareUsed.endsWithAMonth && !Problem.stopped.endsWithAMonth)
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

check("no month is sold where the shop says nothing of it", shop.vpn_month == nil)

// ── A month of the VPN ──

// The same secret and the same fingerprint are in the test of our server (vpn-svc, internal/server/month_test.go).
let month = Month(kept: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
check("the fingerprint is the one that our server makes", month?.paid == "d40fdedcc4de33170bc70a7bcd5a92e891d6f1942990035554722bfbf4f3abd3")
check("half a secret is none", Month(kept: "0011") == nil && Month(kept: nil) == nil)
// The same numbers are in docs/contracts/vpn-month-v1.md.
let carried = MonthCode("0123456789ABCDEFGHJK")
check("a code is the secret of its first month", carried?.month(1)?.secret == "86e286c9f691e82c03ff0058b133cf503db7865f552633f83fbf2caa1bcdae0e")
check("the next month follows from the one before", carried?.month(2)?.secret == "010e0b84123ef4da3d54aa07b2bd72ad9db343570bf23294ac2c1d90806d02a2")
check("and each is paid with a fingerprint", carried?.month(1)?.paid == "7c887656f2785f4cdca309d28cdbeba1259d3b8e72672884c2de6f456af8068f")
check("no month is before the first one, and none after ten years", carried?.month(0) == nil && carried?.month(120) != nil && carried?.month(121) == nil)
check("a code is read in groups of four", carried?.shown == "0123-4567-89AB-CDEF-GHJK" && carried?.scanned == "iogrid-month:0123456789ABCDEFGHJK")
check("a person types it as he likes, and a camera reads it", [" 0123 4567 89ab cdef ghjk\n", "oi23-4567-89AB-CDEF-GHJK", "OL23456789ABCDEFGHJK", "iogrid-month:0123456789ABCDEFGHJK"].allSatisfy { MonthCode($0) == carried })
check("anything else is no code", [nil, "", "0123-4567-89AB-CDEF-GHJ", "0123-4567-89AB-CDEF-GHJKM", "0123-4567-89AB-CDEF-GHJU", "https://iogrid.org"].allSatisfy { MonthCode($0) == nil })
let many = (0..<50).map { _ in MonthCode() }
check("every new code is another one, and good", Set(many.map(\.text)).count == 50 && many.allSatisfy { MonthCode($0.shown) == $0 && MonthCode($0.scanned) == $0 })
var codes = MonthCodes(nil)
codes.renew()
let mine = codes.coming!
codes.renew()
check("a first month has a new code, and a lost answer keeps it", codes.coming == mine && codes.now == nil && codes.own.isEmpty)
codes.enter(many[0])
check("the code of a friend does not push out a month that is paid and not open yet", codes.now == many[0] && codes.coming == mine && MonthCodes(codes.text) == codes)
codes.settle()
check("once it is open, the own code is the one that is shown", codes.now == mine && codes.coming == nil && codes.own == [mine])
codes.leave()
check("whoever paid keeps his code, also when his iPhone is taken off", codes.now == nil && codes.own == [mine] && MonthCodes(codes.text) == codes)
codes.enter(many[1])
codes.leave()
check("who has not paid keeps nothing", codes.own == [mine])
codes.enter(many[1])
codes.pay()
codes.pay()
check("whoever pays the month of a friend keeps that code too, once", codes.own == [mine, many[1]])
codes.renew()
check("a new code changes nothing before it is paid", codes.now == many[1] && codes.coming != nil && codes.coming != many[1] && MonthCodes(codes.text) == codes)
codes.settle()
check("then it is the one of now, and the one before is still there", codes.now != many[1] && codes.own == [mine, many[1], codes.now!])
codes.drop(many[1])
check("nothing is left in it", codes.own == [mine, codes.now!] && MonthCodes(codes.text) == codes)
func isOver(_ said: String) throws -> Bool { try JSONDecoder().decode(Plan.self, from: Data(#"{"used_bytes":0,"free_bytes":5,\#(said)}"#.utf8)).isOver }
let nobody = #""devices":[]"#, somebody = #""devices":[{"device":"3f2a","kind":"iphone","this":true}]"#
check("a code is kept as long as a month of it runs or begins later", try isOver(#""complete":true,"# + nobody) && !isOver(#""complete":true,"# + somebody))
check("and as long as our server does not know whether one more is paid", try !isOver(#""complete":false,"# + nobody) && !isOver(nobody))
let free = try JSONDecoder().decode(Plan.self, from: Data(#"{"used_bytes":1610612736,"free_bytes":2147483648}"#.utf8))
check("a quarter is left", free.until == nil && free.lastDay == nil && free.share == 0.25)
check("more than all is not less than nothing", Plan(paid_until: nil, used_bytes: 9, free_bytes: 5).left == 0)
let paid = try JSONDecoder().decode(Plan.self, from: Data(#"{"paid_until":"2999-02-01T00:00:00Z","used_bytes":0,"free_bytes":2147483648}"#.utf8))
check("the last day is the one before the end", paid.lastDay?.contains("31") == true)
check("a VPN that nobody has stopped is not stopped", free.stopped == nil)
let ended = try JSONDecoder().decode(Plan.self, from: Data(#"{"used_bytes":0,"free_bytes":5,"stopped":{"reason":"Spam.","stopped_at":"2026-12-31T00:00:00Z"}}"#.utf8))
check("a stopped VPN has its reason", ended.stopped?.reason == "Spam.")
check("a month that has ended is none", Plan(paid_until: "2020-02-01T00:00:00Z", used_bytes: 0, free_bytes: 5).until == nil)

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
check("a month is sold", sale.vpn_month == Amount(nano: 60_000_000_000))
check("the price of an order is the one that the shop shows", bought.price == 100 * sale.unit_price)
check("what is paid has arrived", sale.topups.map(\.state) == ["added"] && sale.topups.map(\.id) == [bought.id] && !sale.topups[0].isOpen)
let left: Balance = try answer("balance")
check("a month was paid from the balance", left.available == Amount(nano: 40_000_000_000) && left.lines[0].amount == Amount(nano: -60_000_000_000))
check("a balance is not stopped", !left.frozen)
check("each line says when and what", left.lines.allSatisfy { $0.date != nil } && String(localized: left.lines[0].title) == "A month of the VPN" && String(localized: left.lines[1].title) == "Bought with Ping (test)")

let unpaid: Plan = try answer("plan-free")
check("whoever has used nothing has what the app shows before the first connection", unpaid == .unused && unpaid.share == 1)
let unlimited: Plan = try answer("plan-paid")
check("a month has an end", unlimited.paid_until.flatMap(Date.init(server:)) != nil)
check("its code says how many are paid, and who is on it", unlimited.months == 1 && unlimited.complete == true && unlimited.devices?.map(\.name) == ["iPhone"] && unlimited.devices?.first?.this == true && unlimited.devices?.first?.mark.count == 4)
check("without a code nobody says it", unpaid.months == nil && unpaid.devices == nil)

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
    ("not_enough", .inside, "You do not have enough GRID."),
    ("not_that_many", .inside, "You cannot buy this right now. You have paid nothing."),
    ("too_many_topups", .inside, "Too many purchases are not finished. Please try again in an hour."),
    ("frozen", .inside, "Your GRID cannot be used right now. Write to us, and we tell you why."),
    ("no_ping", .inside, "ioGrid does not answer right now. Nothing is lost."),
    ("no_month", .month, "No paid month has this code. Please look at it again."),
    ("month_full", .month, "Five devices use this month already. Take one of them off, then this one can use it."),
    ("taken_off", .month, "This iPhone was taken off the month. To bring it back, enter the code again."),
    ("month_worn_out", .month, "Ten different devices have used this month, and it takes no more. The next month does."),
]
for (name, step, says) in words {
    check("\(name): \(says)", noes[name].map { Refusal(status: $0.status, code: $0.answer.code).words(at: step) } == says)
}
// What the wallet does with the others is in Wallet.buyMonth.
check("a new price and a month that is not sold have a code", noes["new_price"]?.answer.code == "price_changed" && noes["not_sold"]?.answer.code == "not_offered")
check("who is on a full month can be taken off", noes["month_full"]?.answer.devices?.count == 5 && noes["month_full"]?.answer.devices?.contains { $0.this } == false)
check("no other no is kept", noes.count == words.count + 2)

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
check("the way to a home is a word for our server", try home(invited, 201).get() == Coordinator.Home(id: "s", credential: "c", country: "de"))
check("no home in this country: nobody is there", homeProblem(#"{"code":"no_provider"}"#, 503) == .nobodyThere)
check("no homes at the VPN any more: nobody is there", homeProblem("404 page not found", 404) == .nobodyThere && homeProblem("", 405) == .nobodyThere)
check("the free share and a stop count at a home too", homeProblem("{}", 429) == .shareUsed && homeProblem(#"{"code":"vpn_stopped"}"#, 403) == .stopped)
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
var both = Order(place: "jp-tokyo", shield: .ads, account: "1", customer: "c", privateKey: "a", publicKey: "b")
check("an order of before has no entry", Order(text: both.text)?.entry == nil && !both.text.contains("entry"))
both.entry = .init(places: ["it-milan"], privateKey: "x", publicKey: "y")
check("an order with two computers comes through", Order(text: both.text) == both)
let first = both.into("it-milan", by: both.entry!)
check("the first computer gets a key of its own and no word of the second", first.place == "it-milan" && first.publicKey == "y" && first.privateKey == "x" && first.entry == nil)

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

check("eight bytes make 16 digits", Identity.number(from: [0, 0, 0, 0, 0, 0, 0, 7]) == "0000000000000007")
// The same pair as in billing-svc, TestRegisterConsumerAccount_DeterministicWorkspace.
check("the customer follows from the number, as at our server", Identity.customer(of: "1234567890123456") == "0da7d6fc-a82e-588b-98a0-fcc73b46fcfb")

print(failures == 0 ? "all good" : "\(failures) failed")
exit(failures == 0 ? 0 : 1)
