// What the main screen may say about the tunnel (Refs #701): iOS calls the VPN
// "connected" as soon as the tunnel is up. Only together with answers that come back is
// that "Connected" on the screen.

import type { TunnelStatus } from 'iogrid-tunnel-control';
import { canSwitchOff, tunnelState, type TunnelState } from '@/lib/connection-gate';
import type { TunnelVerdict } from '@/lib/tunnel-watch';

const verdicts: TunnelVerdict[] = ['answers', 'checking', 'silent'];

describe('tunnelState', () => {
  it('needs both for CONNECTED: the word of iOS and answers', () => {
    const statuses: TunnelStatus[] = [
      'invalid',
      'disconnected',
      'connecting',
      'connected',
      'reasserting',
      'disconnecting',
      'unknown',
    ];
    const connected = statuses.flatMap((status) =>
      verdicts
        .filter((verdict) => tunnelState(status, verdict) === 'CONNECTED')
        .map((verdict) => [status, verdict]),
    );
    expect(connected).toEqual([
      ['connected', 'answers'],
      ['reasserting', 'answers'],
    ]);
  });

  it.each<[TunnelStatus, TunnelVerdict, TunnelState]>([
    ['connected', 'checking', 'VERIFYING'],
    ['connected', 'silent', 'NO_CONNECTION'],
    ['reasserting', 'checking', 'VERIFYING'],
    ['reasserting', 'silent', 'NO_CONNECTION'],
    ['connecting', 'checking', 'CONNECTING'],
    ['disconnecting', 'answers', 'DISCONNECTING'],
    ['disconnected', 'silent', 'OFF'],
    ['invalid', 'silent', 'OFF'],
    ['unknown', 'answers', 'OFF'],
  ])('%s and %s is %s', (status, verdict, state) => {
    expect(tunnelState(status, verdict)).toBe(state);
  });
});

it('offers to switch off whenever the tunnel is up, whatever comes through it', () => {
  for (const verdict of verdicts) {
    expect(canSwitchOff(tunnelState('connected', verdict))).toBe(true);
  }
  expect(canSwitchOff(tunnelState('disconnected', 'silent'))).toBe(false);
});
