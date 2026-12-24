/**
 * Pure state-machine helpers for the Main screen's tunnel lifecycle.
 *
 * Extracted out of `src/app/index.tsx` so the logic can be unit-tested
 * without rendering the screen (which pulls in the native
 * `iogrid-tunnel-control` TurboModule + expo-secure-store + the
 * coordinator client — none of which load under `testEnvironment: node`).
 * This mirrors how `src/lib/grid_balance.ts` and `src/lib/wallets/*`
 * keep their pure logic out of the component tree.
 *
 * `failActiveConnectingStep` is the #684-pass-5 "connection state honesty"
 * fix: before it, a failed connect attempt froze the step list on a
 * perpetual spinner and then vanished under the failure alert, so the user
 * never learned WHICH stage broke.
 *
 * The type-only imports below are erased at compile time (ts-jest with
 * `import type`), so importing this module touches zero native code.
 *
 * Refs #580, #591, #684.
 */

import type { ConnectState } from '@/components/connect-button';
import type { ConnectionStep } from '@/components/connection-status';

import type { TunnelState } from '@/lib/connection-gate';

const LOOK: Record<TunnelState, ConnectState> = {
  READING: 'checking',
  UNREADABLE: 'unknown',
  OFF: 'off',
  CONNECTING: 'connecting',
  VERIFYING: 'checking',
  CONNECTED: 'connected',
  NO_CONNECTION: 'no-connection',
  DISCONNECTING: 'disconnecting',
};

/** How the ConnectButton shows a state. Only CONNECTED looks connected. */
export function tunnelToConnectState(state: TunnelState): ConnectState {
  return LOOK[state];
}

/** The step list of a tunnel that is up and waits for its first answer. */
export function lastConnectingStep(steps: ConnectionStep[]): ConnectionStep[] {
  return steps.map((step, i) => ({
    ...step,
    state: i === steps.length - 1 ? ('active' as const) : ('done' as const),
  }));
}

/**
 * Mark the in-progress step as failed when a connect attempt dies (#684
 * pass 5). Flips ONLY the single `active` step to `failed`; `pending` and
 * `done` steps are left untouched so the list reads as "we got this far,
 * then it broke" rather than freezing on a perpetual spinner. Pure +
 * immutable (returns a new array, never mutates the input) so React state
 * updates stay referentially honest and the transform is unit-testable in
 * isolation.
 */
export function failActiveConnectingStep(steps: ConnectionStep[]): ConnectionStep[] {
  return steps.map((st) =>
    st.state === 'active' ? { ...st, state: 'failed' as const } : st,
  );
}
