// The way of WireGuard's counters from the VPN extension to the screen. It crosses two
// processes and two languages, and no compiler looks at both ends. So this reads the
// sources: a name that differs, or a way that iOS does not open, leaves the screen
// without a single reading.

import fs from 'fs';
import path from 'path';

const root = path.resolve(__dirname, '../../..');
const read = (file: string) => fs.readFileSync(path.join(root, file), 'utf8');

const app = read('modules/TunnelControl/ios/TunnelControl.swift');
const bridge = read('modules/TunnelControl/src/index.ts');
const extension = read('native/ios/PacketTunnelProvider/PacketTunnelProvider.swift');
const stats = read('native/ios/PacketTunnelProvider/Stats.swift');
const tunnel = read('native/ios/PacketTunnelProvider/WGTunnel.swift');
const settings = read(
  'vendor/wireguard-apple-swift6/Sources/WireGuardKit/PacketTunnelSettingsGenerator.swift',
);
const question = read('modules/TunnelControl/ios/TunnelQuestion.swift');
const withoutComments = (code: string) => code.replace(/\/\/.*/g, '');

it('asks a question the extension knows', () => {
  const asked = [...app.matchAll(/\["command": "(\w+)"\]/g)].map((m) => m[1]);
  expect(asked).toEqual(['getStats']);
  for (const command of asked) {
    expect(extension).toMatch(new RegExp(`^ {8}case ${command}$`, 'm')); // it is decoded
    expect(extension).toContain(`case .${command}:`); // and answered
  }
  expect(extension).toContain('completionHandler?(stats.flatMap { try? JSONEncoder().encode($0) })');
});

/** The part of `code` from `start` to the next `end`. */
const part = (code: string, start: string, end: string) =>
  code.slice(code.indexOf(start)).split(end)[0];

it('asks each second while the app listens', () => {
  expect(part(app, 'OnStartObserving {', 'OnStopObserving {')).toContain('self.startStatsPolling()');
  expect(part(app, 'func startStatsPolling() {', 'private func')).toContain('self?.pollStats()');
});

it('holds the configuration it has just made, and with it the way to the extension', () => {
  expect(app).toMatch(/let configureAndStart: [^=]+= \{ mgr in\n {10}self\.manager = mgr\n/);
});

it('reads the names the extension writes', () => {
  const written = [...stats.matchAll(/case \w+ = "(\w+)"/g)].map((m) => m[1]).sort();
  const wanted = [...bridge.matchAll(/: e\.(\w+),/g)].map((m) => m[1]).sort();
  expect(wanted.length).toBeGreaterThan(0);
  expect(written).toEqual(wanted);
});

it.each([
  ['tx_bytes', 'tx', 'bytesSent', 'bytes_sent', 'sent'],
  ['rx_bytes', 'rx', 'bytesReceived', 'bytes_received', 'received'],
])("keeps WireGuard's %s apart from the other direction", (key, counter, field, name, shown) => {
  expect(stats).toMatch(new RegExp(`case "${key}":\\s+${counter} = `));
  expect(stats).toMatch(new RegExp(`\\b${field}: ${counter},`));
  expect(stats).toContain(`case ${field} = "${name}"`);
  expect(bridge).toMatch(new RegExp(`\\b${shown}: e\\.${name},`));
});

it('asks its question through the tunnel: the name server is one of the tunnel', () => {
  const [, asked] = question.match(/ask\(host: NWEndpoint\.Host = "([\d.]+)"/) ?? [];
  expect(tunnel).toMatch(new RegExp(`dnsServers: \\[String\\] = \\["${asked}"`));
  expect(withoutComments(app)).toContain('TunnelQuestion.ask()');
});

it('says connected to iOS only after a handshake (#701)', () => {
  // completionHandler(nil) is what iOS takes for "connected".
  expect(extension.split('completionHandler(nil)')).toHaveLength(2);
  const confirmed = part(extension, 'if StatsParser.handshakeConfirmed(runtime: runtime) {', '} else');
  expect(confirmed).toContain('completionHandler(nil)');
});

it('takes both families of addresses into the tunnel and keeps it alive', () => {
  // The routes follow from the addresses the peer may have; WireGuardKit sets them.
  expect(tunnel).toContain('peer.allowedIPs = cfg.allowedIPs.compactMap');
  expect(settings).toContain('ipv4Settings.includedRoutes = ipv4IncludedRoutes');
  expect(settings).toContain('ipv6Settings.includedRoutes = ipv6IncludedRoutes');
  // And nobody else sets any: two that read the same values may disagree (#1119).
  expect(extension).not.toContain('setTunnelNetworkSettings(');
  expect(tunnel).toContain('peer.persistentKeepAlive = 25');
});

it('knows the error of a home that does not answer by its number', () => {
  const [, number] = read('src/lib/connection-notice.ts').match(/HOME_DOES_NOT_ANSWER = (\d+)/) ?? [];
  expect(extension).toContain(`case .homeDoesNotAnswer: return ${number}`);
  expect(extension).toContain('static let errorDomain = "io.iogrid.tunnel"');
});

it('needs no App Group, which neither target has', () => {
  // Read without its comments, which name the entitlement.
  const entitlements = read(
    'native/ios/PacketTunnelProvider/PacketTunnelProvider.entitlements',
  ).replace(/<!--[\s\S]*?-->/g, '');
  expect(entitlements).not.toContain('application-groups');
  expect(read('app.json')).not.toContain('application-groups');
  expect(withoutComments(read('plugins/with-network-extension.ts'))).not.toContain(
    'application-groups',
  );
  const code = withoutComments(app + extension);
  expect(code).toContain('UserDefaults.standard');
  expect(code).not.toContain('UserDefaults(suiteName:');
});

it('plays a tunnel in the simulator only', () => {
  // Every use of PlayedTunnel stands between #if targetEnvironment(simulator) and #endif.
  const forPhones = app.replace(/#if targetEnvironment\(simulator\)[\s\S]*?#endif/g, '');
  expect(app).toContain('enum PlayedTunnel');
  expect(forPhones).not.toMatch(/PlayedTunnel|playTunnel/);
});
