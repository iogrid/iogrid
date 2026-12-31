/**
 * The plain words of the main screen about the VPN: what is wrong, what the app does,
 * what the person can do. Pure, so jest reads them without the screen.
 */

import type { RegionRow } from '@/lib/coordinator';
import type { TunnelState } from '@/lib/connection-gate';
import type { EndReason } from 'iogrid-tunnel-control';

export type HomesOnline = 'unknown' | 'some' | 'none' | 'none-in-region';

/** What the server's list says about the region the person chose (`null`: any region). */
export function homesOnline(regions: RegionRow[], chosen: string | null): HomesOnline {
  const online = regions.filter((row) => row.healthyProviders > 0);
  if (online.length === 0) return 'none';
  if (chosen === null || online.some((row) => row.region === chosen)) return 'some';
  return 'none-in-region';
}

export interface Notice {
  title: string;
  text: string;
}

export function connectionNotice(state: TunnelState, homes: HomesOnline): Notice | null {
  if (state === 'NO_CONNECTION') {
    return {
      title: 'No connection through the VPN at the moment',
      text:
        'ioGrid keeps trying, and this page says Connected again when it works. Until then ' +
        'your apps have no internet. Switching the VPN off and connecting again may bring ' +
        'another home. While it is off, your apps use your own connection, without its ' +
        'protection.',
    };
  }
  if (state === 'UNREADABLE') {
    return {
      title: 'The iPhone does not say whether the VPN is on',
      text:
        'ioGrid keeps asking. You can see it in the iPhone settings: General, then VPN & ' +
        'Device Management.',
    };
  }
  if (state !== 'OFF') return null;
  if (homes === 'none') {
    return {
      title: 'No home is online at the moment',
      text:
        'The VPN goes through the home of another person, and none is there right now. ' +
        'You cannot connect until one is. This page looks again by itself.',
    };
  }
  if (homes === 'none-in-region') {
    return {
      title: 'No home is online in this region',
      text:
        'Other regions have one: choose another below, or Best (auto). This page looks ' +
        'again by itself.',
    };
  }
  return null;
}

/** The server found no home for the session. */
export function noHomeFree(chosen: string | null): Notice {
  return {
    title: 'Could not connect',
    text:
      chosen === null
        ? 'No home is online for the VPN at the moment. Please try again later.'
        : 'No home is online in the region you chose. Choose another one, or Best (auto).',
  };
}

/** PacketTunnelError.homeDoesNotAnswer in the extension. */
const HOME_DOES_NOT_ANSWER = 4;

/** The VPN did not start. `why` is what iOS says about it, if it says anything. */
export function couldNotConnect(why: EndReason | null): Notice {
  const homeIsSilent = why?.domain === 'io.iogrid.tunnel' && why.code === HOME_DOES_NOT_ANSWER;
  let more = 'Please try again.';
  if (homeIsSilent) more = 'The chosen place does not answer. Try again, or choose another one.';
  else if (why) more = `The reason, for ioGrid: ${why.text} (${why.domain} ${why.code})`;
  return { title: 'Could not connect', text: `The VPN did not start, and it is off. ${more}` };
}

export const COULD_NOT_SWITCH_OFF: Notice = {
  title: 'The VPN is still on',
  text:
    'ioGrid could not switch it off. You can do it in the iPhone settings: ' +
    'General, then VPN & Device Management.',
};

/**
 * What VoiceOver says when the state changes. Nothing for the states whose notice says it,
 * nor before iOS has said anything.
 */
export const SPOKEN: Record<TunnelState, string | null> = {
  READING: null,
  UNREADABLE: null,
  OFF: 'The VPN is off',
  CONNECTING: 'Connecting',
  VERIFYING: 'Checking the connection',
  CONNECTED: 'Connected',
  NO_CONNECTION: null,
  DISCONNECTING: 'Switching the VPN off',
};
