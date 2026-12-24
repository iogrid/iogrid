/**
 * The plain words of the main screen about the VPN: what is wrong, what the app does,
 * what the person can do. Pure, so jest reads them without the screen.
 */

import type { RegionRow } from '@/lib/coordinator';
import type { TunnelState } from '@/lib/connection-gate';
import type { TunnelProblem } from '@/lib/tunnel-monitor';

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
        'iogrid keeps trying, and this page says Connected again when it works. Until then ' +
        'your apps have no internet. If you switch the VPN off, they use your own ' +
        'connection, without its protection.',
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

export function problemNotice(problem: TunnelProblem): Notice {
  return problem === 'could-not-connect'
    ? {
        title: 'Could not connect',
        text: 'The home that was chosen does not answer. The VPN is off. Please try again.',
      }
    : {
        title: 'The VPN is still on',
        text:
          'iogrid could not switch it off. You can do it in the iPhone settings: ' +
          'General, then VPN & Device Management.',
      };
}
