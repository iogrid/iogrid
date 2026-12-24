// May `startTunnel` keep the VPN configuration iOS has, or must it make a new one?
// (#789) A file of its own that needs nothing of the phone, so scripts/test-swift.sh can
// run it. src/lib/device-key-gate.ts holds the same rule and its story: change both.

enum TunnelManagerDecision {
  /// Reuse the installed manager untouched (steady state, no system prompt).
  case reuse
  /// Tear down any installed manager + install a fresh one (drift / legacy).
  case recreate

  /// Decide reuse vs. recreate from the baked vs. desired identity fields.
  ///
  /// REUSE iff ALL of:
  ///   - an installed manager exists (`hasManager`), AND
  ///   - we hold a non-empty current device private key, AND
  ///   - the manager's baked clientPrivateKey == that current device key
  ///     (this is the #789 guard: a STALE baked client key — e.g. one
  ///     left over from an expired session — forces
  ///     recreate so iOS installs the current key into the NE), AND
  ///   - the baked peerPublicKey == the desired server key, AND
  ///   - the baked peerEndpoint == the desired endpoint.
  /// Otherwise RECREATE. A leftover manager with no baked client key
  /// (`bakedClientPriv == nil`, e.g. an older build's config) also recreates
  /// because `nil != currentClientPriv` for any non-empty current key.
  static func decide(
    hasManager: Bool,
    currentClientPriv: String,
    bakedClientPriv: String?,
    bakedPeerPub: String?,
    bakedPeerEndpoint: String?,
    desiredPeerPub: String,
    desiredPeerEndpoint: String
  ) -> TunnelManagerDecision {
    let canReuse =
      hasManager &&
      !currentClientPriv.isEmpty &&
      bakedClientPriv == currentClientPriv &&
      bakedPeerPub == desiredPeerPub &&
      bakedPeerEndpoint == desiredPeerEndpoint
    return canReuse ? .reuse : .recreate
  }
}
