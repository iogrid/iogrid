// A program like Safari: it keeps its connection to a website and asks again on it, twice a second. Each line says when,
// whose address the website saw ("own", "none", "another"), and whether the connection was the one of before.
//
//   OWN=<own address> swift open.swift <seconds>
import Foundation

final class Measured: NSObject, URLSessionTaskDelegate {
    var wasOpen = false, kind = ""
    func urlSession(_ s: URLSession, task: URLSessionTask, didFinishCollecting m: URLSessionTaskMetrics) {
        if let last = m.transactionMetrics.last { (wasOpen, kind) = (last.isReusedConnection, last.networkProtocolName ?? "") }
    }
}

let settings = URLSessionConfiguration.ephemeral
settings.timeoutIntervalForRequest = 3
settings.requestCachePolicy = .reloadIgnoringLocalCacheData
let measured = Measured()
let session = URLSession(configuration: settings, delegate: measured, delegateQueue: nil)
let own = ProcessInfo.processInfo.environment["OWN"] ?? "", begun = Date()
setvbuf(stdout, nil, _IOLBF, 0)
while Date().timeIntervalSince(begun) < Double(CommandLine.arguments[1])! {
    let done = DispatchSemaphore(value: 0)
    var seen = "none"
    session.dataTask(with: URL(string: "https://www.cloudflare.com/cdn-cgi/trace")!) { data, _, _ in
        let lines = String(decoding: data ?? Data(), as: UTF8.self).split(separator: "\n")
        if let ip = lines.first(where: { $0.hasPrefix("ip=") }) { seen = ip.dropFirst(3) == own ? "own" : "another" }
        done.signal()
    }.resume()
    done.wait()
    usleep(50_000)
    print(String(format: "%.1f", Date().timeIntervalSince(begun)), seen, measured.kind, measured.wasOpen ? "the same connection" : "a new connection")
    usleep(450_000)
}
