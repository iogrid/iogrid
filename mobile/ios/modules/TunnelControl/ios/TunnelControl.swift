// TunnelControl — Expo native module bridging the JS layer to
// NETunnelProviderManager. The JS app calls `startTunnel(config)` and
// this module:
//   1. Loads (or creates) the saved NETunnelProviderManager preference
//   2. Configures it with the customer/peer details from JS
//   3. Saves to system VPN preferences (triggers iOS "Allow VPN
//      configuration" sheet on first run)
//   4. Calls connection.startVPNTunnel()
//
// The PacketTunnelProvider extension (mobile/ios/native/ios/PacketTunnelProvider/)
// then receives this config + starts the WireGuard tunnel + the
// roaming NWPathMonitor (#572).
//
// Refs #568. Pairs with the JS wrapper at src/index.ts.

import CryptoKit
import ExpoModulesCore
import NetworkExtension
#if targetEnvironment(simulator)
import UIKit
#endif

public class TunnelControlModule: Module {
  /// PacketTunnelProvider extension bundle identifier — must match the
  /// EXTENSION_BUNDLE_ID constant in
  /// mobile/ios/scripts/add-network-extension-target.rb. If these
  /// drift, NETunnelProviderManager.saveToPreferences silently fails
  /// (the OS won't load an extension whose bundle ID doesn't match
  /// what's in PreferencesController). One source of truth as a
  /// static constant on this module, referenced everywhere below.
  /// (#577 MINOR 2)
  public static let extensionBundleIdentifier = "io.iogrid.app.PacketTunnelProvider"

  /// Holds the strong reference to the NEVPNStatusDidChange observer
  /// so removeObserver(_:) on OnStopObserving has a valid handle to
  /// release. Setting an observer with addObserver(forName:...) returns
  /// an opaque NSObjectProtocol; passing `self` to removeObserver
  /// wouldn't actually deregister this closure-based observer.
  /// (CONTRIBUTING gotcha #17 / #22.)
  private var statusObserver: NSObjectProtocol?

  /// The VPN configuration as last read. Kept, because iOS reports status changes
  /// only for a connection that somebody holds, and the stats poll needs its session.
  private var manager: NETunnelProviderManager?

  /// Asks the extension for WireGuard's counters while JS listens. iOS stops the
  /// timer with the app, so nothing is asked in the background.
  private var statsTimer: DispatchSourceTimer?
  private static let statsPollIntervalMs: Int = 1_000

  /// UserDefaults keys for the device's persistent WireGuard keypair. The
  /// keypair is generated ONCE per install (here, in the app process) and
  /// reaches the PacketTunnelProvider extension in providerConfiguration,
  /// so the device's public key is stable across sessions and the app can
  /// hand it to vpn-svc at session-request time. (#701:
  /// before this, the app sent a stub public key and started the tunnel
  /// with an EMPTY peerPublicKey — the extension's WGTunnel build then
  /// threw `missingField("peerPublicKey")`, so the tunnel never resolved
  /// a peer. The provider also never learned the device key, so the WG
  /// handshake could not complete.)
  private static let devicePrivKeyDefaultsKey = "io.iogrid.device.wg.privateKey"
  private static let devicePubKeyDefaultsKey  = "io.iogrid.device.wg.publicKey"

  public func definition() -> ModuleDefinition {
    Name("TunnelControl")

    // MARK: - device keypair ---------------------------------------------------

    // Ensure a stable device WireGuard keypair exists and return its
    // base64 PUBLIC key. The private key never leaves native code: it is
    // persisted in the app's own UserDefaults and injected into the tunnel
    // config by `startTunnel` below. WireGuard keys are raw 32-byte Curve25519,
    // base64-encoded — exactly CryptoKit's Curve25519.KeyAgreement raw
    // representation, so no WireGuardKit dependency is needed here.
    AsyncFunction("ensureDeviceKeypair") { (promise: Promise) in
      // #701 fix: persist the device WG keypair in the MAIN APP's standard
      // UserDefaults — NOT the App Group. The App Group entitlement
      // (`group.io.iogrid.app`) is configured ONLY on the tunnel-extension
      // target, so `UserDefaults(suiteName:)` returned nil in the main app
      // and this AsyncFunction rejected with NO_APP_GROUP → the device sent
      // an empty key → the provider never bound it as a peer → the WG
      // handshake never completed → the app hung at "resolving peer". The
      // private half reaches the extension via providerConfiguration
      // (startTunnel below), so the connection needs no App Group at all.
      //
      // INVERSION (#701, G1 v2): the PRIVATE key is the single source of
      // truth — it is what the NE actually SIGNS the WG handshake with. The
      // public key we hand to vpn-svc MUST be the public half of THAT exact
      // private key, or the server registers a pubkey the NE never signs for
      // ("did not decapsulate against any known peer"). So when a persisted
      // private key exists we DERIVE the public key from it every time
      // (re-storing it if absent/stale) instead of trusting a separately
      // persisted public string that could drift. Only when there is no
      // private key at all do we generate a fresh keypair. CryptoKit's
      // Curve25519.KeyAgreement raw public representation == `wg pubkey`.
      let defaults = UserDefaults.standard
      if let privB64 = defaults.string(forKey: Self.devicePrivKeyDefaultsKey),
         !privB64.isEmpty,
         let privData = Data(base64Encoded: privB64),
         let priv = try? Curve25519.KeyAgreement.PrivateKey(rawRepresentation: privData) {
        // Derive the public key FROM the stored private key (source of truth).
        let pubB64 = priv.publicKey.rawRepresentation.base64EncodedString()
        // Keep the cached public string in sync so other readers (stats UI,
        // diagnostics) see the correct value; harmless if already equal.
        if defaults.string(forKey: Self.devicePubKeyDefaultsKey) != pubB64 {
          defaults.set(pubB64, forKey: Self.devicePubKeyDefaultsKey)
        }
        promise.resolve(pubB64)
        return
      }
      // No usable private key persisted yet → generate a fresh keypair once.
      let priv = Curve25519.KeyAgreement.PrivateKey()
      let privB64 = priv.rawRepresentation.base64EncodedString()
      let pubB64 = priv.publicKey.rawRepresentation.base64EncodedString()
      defaults.set(privB64, forKey: Self.devicePrivKeyDefaultsKey)
      defaults.set(pubB64, forKey: Self.devicePubKeyDefaultsKey)
      promise.resolve(pubB64)
    }

    // MARK: - status -----------------------------------------------------------

    AsyncFunction("getStatus") { (promise: Promise) in
      #if targetEnvironment(simulator)
      if PlayedTunnel.isOn { return promise.resolve("connected") }
      #endif
      self.loadManager { manager, error in
        if let error = error {
          promise.reject("LOAD_FAILED", error.localizedDescription)
          return
        }
        guard let manager = manager else {
          promise.resolve("disconnected")
          return
        }
        promise.resolve(statusString(manager.connection.status))
      }
    }

    // MARK: - startTunnel ------------------------------------------------------

    AsyncFunction("startTunnel") { (config: TunnelConfig, promise: Promise) in
      self.loadManager { manager, _ in
        // The one entry of this app in the VPN settings stays for good. iOS asks the person for
        // a permission and the passcode for every new one, so a new one for each country would
        // ask at each change. But iOS may go on with the values of an older start when an entry
        // is only saved again (seen on a phone, #701 and #789): so this start hands its values
        // over itself, as options, and the extension takes those before the saved ones.
        let currentPriv = UserDefaults.standard.string(forKey: Self.devicePrivKeyDefaultsKey) ?? ""

        let configureAndStart: (NETunnelProviderManager) -> Void = { mgr in
          self.manager = mgr
          let proto = NETunnelProviderProtocol()
          proto.providerBundleIdentifier = TunnelControlModule.extensionBundleIdentifier
          proto.serverAddress = config.peerEndpoint  // arbitrary display string for system VPN list
          var providerConfig: [String: String] = [
            "peerPublicKey": config.peerPublicKey,
            "peerEndpoint": config.peerEndpoint,
            "customerInnerCIDR": config.customerInnerCIDR,
            "allowedIPs": config.allowedIPs,
            "region": config.region,
            "sessionId": config.sessionId,
          ]
          // The device's persistent WG private key (main-app standard
          // UserDefaults, generated by ensureDeviceKeypair) whose PUBLIC half
          // the app registered with vpn-svc — so the provider accepts this
          // device as a peer and the handshake completes. Passed via
          // providerConfiguration (the extension reads clientPrivateKey from
          // there first), so no App Group entitlement is needed. The private
          // key stays native; JS never sees it. (#701)
          if !currentPriv.isEmpty {
            providerConfig["clientPrivateKey"] = currentPriv
          }
          proto.providerConfiguration = providerConfig
          mgr.protocolConfiguration = proto
          mgr.localizedDescription = "ioGrid VPN"
          mgr.isEnabled = true

          mgr.saveToPreferences { saveErr in
            if let saveErr = saveErr {
              promise.reject("SAVE_FAILED", saveErr.localizedDescription)
              return
            }
            // After save, reload to get the system-assigned UUID + the
            // active connection object (Apple's documented requirement).
            mgr.loadFromPreferences { loadErr in
              if let loadErr = loadErr {
                promise.reject("RELOAD_FAILED", loadErr.localizedDescription)
                return
              }
              do {
                try mgr.connection.startVPNTunnel(
                  options: providerConfig.mapValues { $0 as NSString })
                promise.resolve(nil)
              } catch let err {
                promise.reject("START_FAILED", err.localizedDescription)
              }
            }
          }
        }

        configureAndStart(manager ?? NETunnelProviderManager())
      }
    }

    // MARK: - stopTunnel ------------------------------------------------------

    AsyncFunction("stopTunnel") { (promise: Promise) in
      #if targetEnvironment(simulator)
      if PlayedTunnel.isOn {
        PlayedTunnel.isOn = false
        self.sendEvent("status", ["status": "disconnected"])
        return promise.resolve(nil)
      }
      #endif
      self.loadManager { manager, error in
        if let error = error {
          promise.reject("LOAD_FAILED", error.localizedDescription)
          return
        }
        guard let manager = manager else {
          promise.resolve(nil)
          return
        }
        manager.connection.stopVPNTunnel()
        promise.resolve(nil)
      }
    }

    // MARK: - whyItEnded ------------------------------------------------------

    // Why the tunnel ended the last time: the error of our extension, or one of iOS itself.
    AsyncFunction("whyItEnded") { (promise: Promise) in
      self.loadManager { manager, _ in
        guard let connection = manager?.connection else { return promise.resolve(nil) }
        connection.fetchLastDisconnectError { error in
          guard let error = error as NSError? else { return promise.resolve(nil) }
          promise.resolve([
            "domain": error.domain, "code": error.code, "text": error.localizedDescription,
          ])
        }
      }
    }

    // MARK: - sendMessage (to PacketTunnelProvider) ---------------------------
    //
    // For the roaming flow (#572), JS can ask the extension for its
    // current status or force a re-probe. Routed via
    // NETunnelProviderSession.sendProviderMessage which the
    // extension's handleAppMessage receives.

    AsyncFunction("sendProviderMessage") { (command: String, promise: Promise) in
      self.loadManager { manager, _ in
        // #577 MINOR 3 fix: previously assembled JSON via string
        // interpolation — one careless caller with a quote or
        // backslash in `command` produced invalid JSON. Use
        // JSONSerialization so the wire shape is always parseable.
        guard
          let session = manager?.connection as? NETunnelProviderSession,
          let data = try? JSONSerialization.data(
            withJSONObject: ["command": command],
            options: [])
        else {
          promise.reject("NO_SESSION", "tunnel session not available")
          return
        }
        do {
          try session.sendProviderMessage(data) { response in
            if let response = response, let str = String(data: response, encoding: .utf8) {
              promise.resolve(str)
            } else {
              promise.resolve(nil)
            }
          }
        } catch {
          promise.reject("SEND_FAILED", error.localizedDescription)
        }
      }
    }

    // MARK: - ask -------------------------------------------------------------
    //
    // The answer is not read here: it shows in the counters, like any other data
    // that comes back.

    Function("ask") { () -> Void in
      TunnelQuestion.ask()
    }

    // MARK: - status change events --------------------------------------------
    //
    // Emit "status" events whenever NETunnelProviderManager's
    // connection changes state. JS subscribes via the Expo module
    // event API.
    //
    // ALSO emit "stats" events every ~1s with WireGuard's counters, as
    // the PacketTunnelProvider extension answers them (#587).

    Events("status", "stats")

    OnStartObserving {
      // Status observer — keep a strong ref so OnStopObserving can
      // remove it cleanly (CONTRIBUTING #17/#22).
      self.statusObserver = NotificationCenter.default.addObserver(
        forName: .NEVPNStatusDidChange,
        object: nil,
        queue: .main
      ) { [weak self] notification in
        guard
          let connection = notification.object as? NEVPNConnection,
          let self = self
        else { return }
        self.sendEvent("status", ["status": statusString(connection.status)])
      }

      self.startStatsPolling()
    }

    OnStopObserving {
      if let observer = self.statusObserver {
        NotificationCenter.default.removeObserver(observer)
        self.statusObserver = nil
      }
      self.stopStatsPolling()
    }
  }

  // ── Stats poll (#587) ──────────────────────────────────────────────

  private func startStatsPolling() {
    stopStatsPolling()
    let timer = DispatchSource.makeTimerSource(queue: .main)
    timer.schedule(deadline: .now() + .milliseconds(Self.statsPollIntervalMs),
                   repeating: .milliseconds(Self.statsPollIntervalMs))
    timer.setEventHandler { [weak self] in
      self?.pollStats()
    }
    timer.resume()
    self.statsTimer = timer
  }

  private func stopStatsPolling() {
    statsTimer?.cancel()
    statsTimer = nil
  }

  private func pollStats() {
    #if targetEnvironment(simulator)
    if PlayedTunnel.isOn { return sendEvent("stats", PlayedTunnel.stats()) }
    #endif
    guard let session = manager?.connection as? NETunnelProviderSession,
          session.status == .connected || session.status == .reasserting,
          let question = try? JSONSerialization.data(withJSONObject: ["command": "getStats"])
    else {
      return
    }
    // It throws when the extension has just ended; the status event says so.
    try? session.sendProviderMessage(question) { [weak self] answer in
      guard let answer = answer,
            let stats = (try? JSONSerialization.jsonObject(with: answer)) as? [String: Any]
      else {
        return
      }
      // JS types it as { session_id, bytes_sent, ... } (src/index.ts).
      self?.sendEvent("stats", stats)
    }
  }

  // ── Helpers ─────────────────────────────────────────────────────

  private func loadManager(completion: @escaping (NETunnelProviderManager?, Error?) -> Void) {
    NETunnelProviderManager.loadAllFromPreferences { managers, error in
      if let error = error {
        completion(nil, error)
        return
      }
      // The app keeps one configuration. Should iOS have several, the one in use counts.
      let inUse = managers?.first {
        $0.connection.status != .disconnected && $0.connection.status != .invalid
      }
      self.manager = inUse ?? managers?.first
      completion(self.manager, nil)
    }
  }
}

#if targetEnvironment(simulator)
// ── A tunnel for pictures ──────────────────────────────────────────

/// The simulator has no VPN. Started with `-playTunnel YES`, the app gets the counters of
/// a made-up tunnel here instead: answers come back, stop, and return. What the screen
/// makes of them is the app's own code. Compiled for the simulator only, so no build for a
/// phone holds it. scripts/build-for-simulator.sh takes the pictures and reads the words.
enum PlayedTunnel {
  static var isOn = UserDefaults.standard.bool(forKey: "playTunnel")
  private static let began = Date()
  /// Seconds without answers. The home still takes packets and keeps WireGuard alive.
  private static let silence = 12...45

  static func stats() -> [String: Any] {
    noteWords()
    let now = Date()
    let seconds = Int(now.timeIntervalSince(began))
    let silent = min(max(seconds - silence.lowerBound, 0), silence.count)
    let answering = seconds - silent
    return [
      "session_id": "played",
      "bytes_sent": 48_200 + answering * 2_310 + silent * 96,
      "bytes_received": 731_500 + answering * 18_640 + silent / 10 * 32,
      "handshake_age_seconds": 20 + seconds % 100,
      "path_latency_ms": -1,
      "captured_at_unix_ms": Int(now.timeIntervalSince1970 * 1000),
    ]
  }

  /// Writes down what is on the screen, one text per line.
  private static func noteWords() {
    let windows = UIApplication.shared.connectedScenes
      .compactMap { $0 as? UIWindowScene }.flatMap { $0.windows }
    let words = windows.flatMap { texts(in: $0) }.joined(separator: "\n")
    let file = FileManager.default.temporaryDirectory.appendingPathComponent("words.txt")
    try? words.write(to: file, atomically: true, encoding: .utf8)
  }

  private static func texts(in view: UIView) -> [String] {
    let own = view.accessibilityLabel.map { [$0] } ?? []
    return own + view.subviews.flatMap { texts(in: $0) }
  }
}
#endif

// ── Record types ───────────────────────────────────────────────────

struct TunnelConfig: Record {
  @Field var peerPublicKey: String
  @Field var peerEndpoint: String
  @Field var customerInnerCIDR: String
  @Field var allowedIPs: String
  @Field var region: String
  @Field var sessionId: String
}

// ── Status mapping ─────────────────────────────────────────────────

private func statusString(_ s: NEVPNStatus) -> String {
  switch s {
  case .invalid:       return "invalid"
  case .disconnected:  return "disconnected"
  case .connecting:    return "connecting"
  case .connected:     return "connected"
  case .reasserting:   return "reasserting"
  case .disconnecting: return "disconnecting"
  @unknown default:    return "unknown"
  }
}
