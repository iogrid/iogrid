/**
 * What the main screen may say about the tunnel.
 *
 * iOS calls the VPN "connected" as soon as the tunnel is up, and goes on doing so when
 * the other side falls silent. So its word is needed for "Connected" but not enough: the
 * screen says it only while answers come back (tunnel-watch.ts), says that nothing gets
 * through when they stop, and says "Connected" again when they return.
 *
 * Pure: no React, no native code.
 */

import type { TunnelStatus } from 'iogrid-tunnel-control';
import type { TunnelVerdict } from '@/lib/tunnel-watch';

export type TunnelState =
  | 'OFF'
  | 'CONNECTING'
  /** The tunnel is up; no answer has been seen yet. */
  | 'VERIFYING'
  | 'CONNECTED'
  /** The tunnel is up and nothing gets through. iOS and WireGuard keep trying. */
  | 'NO_CONNECTION'
  | 'DISCONNECTING';

export function tunnelState(status: TunnelStatus, verdict: TunnelVerdict): TunnelState {
  switch (status) {
    case 'connecting':
      return 'CONNECTING';
    case 'disconnecting':
      return 'DISCONNECTING';
    case 'connected':
    case 'reasserting': // the tunnel stays up while it takes a new address
      if (verdict === 'silent') return 'NO_CONNECTION';
      return verdict === 'answers' && status === 'connected' ? 'CONNECTED' : 'VERIFYING';
    default:
      return 'OFF';
  }
}

/** While this is true the phone's traffic goes into the tunnel, and the person can end that. */
export function canSwitchOff(state: TunnelState): boolean {
  return state === 'VERIFYING' || state === 'CONNECTED' || state === 'NO_CONNECTION';
}
