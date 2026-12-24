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

it('asks a question the extension knows', () => {
  const asked = [...app.matchAll(/\["command": "(\w+)"\]/g)].map((m) => m[1]);
  expect(asked).toEqual(['getStats']);
  for (const command of asked) {
    expect(extension).toMatch(new RegExp(`^ {8}case ${command}$`, 'm')); // it is decoded
    expect(extension).toContain(`case .${command}:`); // and answered
  }
});

it('reads the names the extension writes', () => {
  const written = [...stats.matchAll(/case \w+ = "(\w+)"/g)].map((m) => m[1]).sort();
  const wanted = [...bridge.matchAll(/: e\.(\w+),/g)].map((m) => m[1]).sort();
  expect(wanted.length).toBeGreaterThan(0);
  expect(written).toEqual(wanted);
});

it('needs no App Group, which neither target has', () => {
  // Read without its comments, which name the entitlement.
  const entitlements = read(
    'native/ios/PacketTunnelProvider/PacketTunnelProvider.entitlements',
  ).replace(/<!--[\s\S]*?-->/g, '');
  expect(entitlements).not.toContain('application-groups');
  const code = (app + extension).replace(/\/\/.*/g, '');
  expect(code).toContain('UserDefaults.standard');
  expect(code).not.toContain('UserDefaults(suiteName:');
});

it('plays a tunnel in the simulator only', () => {
  // Every use of PlayedTunnel stands between #if targetEnvironment(simulator) and #endif.
  const forPhones = app.replace(/#if targetEnvironment\(simulator\)[\s\S]*?#endif/g, '');
  expect(app).toContain('enum PlayedTunnel');
  expect(forPhones).not.toMatch(/PlayedTunnel|playTunnel/);
});
