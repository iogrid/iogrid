/**
 * Follows the tunnel for the main screen: takes what iOS says about it and the counters
 * of the extension, asks a question through it when they show no answer, and reports one
 * state to show. Nothing here needs our server.
 *
 * No React and no native import: the native module and the clock are handed in, so jest
 * drives both.
 */

import type { TunnelControl, TunnelStats, TunnelStatus } from 'iogrid-tunnel-control';
import { tunnelState, type TunnelState } from '@/lib/connection-gate';
import {
  beginWatch,
  isAskDue,
  judge,
  REKEY_TIMEOUT_MS,
  SILENCE_LIMIT_MS,
  withReading,
  type TunnelWatch,
} from '@/lib/tunnel-watch';

const BEAT_MS = 1_000;

export type TunnelProblem = 'could-not-connect' | 'could-not-switch-off';

export interface TunnelView {
  state: TunnelState;
  sentBytes: number;
  receivedBytes: number;
}

export const FIRST_VIEW: TunnelView = { state: 'READING', sentBytes: 0, receivedBytes: 0 };

export interface TunnelMonitorOptions {
  control: Pick<
    typeof TunnelControl,
    'getStatus' | 'onStatusChange' | 'onStatsUpdate' | 'stopTunnel' | 'ask'
  >;
  /** Milliseconds of a clock that only runs forward, also while the app sleeps. */
  now: () => number;
  onView: (view: TunnelView) => void;
  onProblem: (problem: TunnelProblem) => void;
}

const isUp = (status: TunnelStatus | null) => status === 'connected' || status === 'reasserting';
const isDown = (status: TunnelStatus | null) =>
  status === 'disconnected' || status === 'invalid' || status === 'unknown';

export class TunnelMonitor {
  /** What iOS said last; null while it is not known. */
  private status: TunnelStatus | null = null;
  private statusEvents = 0;
  /**
   * Since when the app needs a fresh word of iOS; null when it has one. It is asked for at
   * each beat until it comes: iOS reports changes only once it has answered.
   */
  private lookingSince: number | null;
  private watch: TunnelWatch;
  private view = FIRST_VIEW;
  /** When this last ran. */
  private awakeAt: number;
  /** The person tapped Connect, and the tunnel is not up yet. */
  private attempt: { startedAt: number | null; seen: boolean } | null = null;
  /** The person switched off, and the tunnel is not down yet. */
  private stoppingSince: number | null = null;

  constructor(private readonly options: TunnelMonitorOptions) {
    const now = options.now();
    this.lookingSince = now;
    this.awakeAt = now;
    this.watch = beginWatch(now);
  }

  /** Starts following. Returns what ends it. */
  start(): () => void {
    const { control } = this.options;
    const status = control.onStatusChange((event) => {
      this.statusEvents += 1;
      this.wake();
      this.setStatus(event.status);
    });
    const stats = control.onStatsUpdate((reading) => this.setReading(reading));
    const timer = setInterval(() => this.beat(), BEAT_MS);
    // The VPN outlives the app: it may be up since long before this start.
    void this.look();
    return () => {
      status.remove();
      stats.remove();
      clearInterval(timer);
    };
  }

  /** The person tapped Connect: a home is being asked for. False when the VPN is not off. */
  connectBegins(): boolean {
    if (this.state() !== 'OFF') return false;
    this.attempt = { startedAt: null, seen: false };
    this.show();
    return true;
  }

  /** iOS took the order to start the tunnel. */
  connectOrdered(): void {
    if (this.attempt) this.attempt.startedAt = this.options.now();
  }

  /** The attempt ended before iOS was asked to start anything. */
  connectEnds(): void {
    this.attempt = null;
    this.show();
  }

  async switchOff(): Promise<void> {
    this.stoppingSince = this.options.now();
    this.show();
    try {
      await this.options.control.stopTunnel();
    } catch {
      this.stoppingSince = -Infinity; // refused: nothing to wait for
    }
    await this.look();
  }

  private setStatus(status: TunnelStatus): void {
    const wasUp = isUp(this.status);
    this.status = status;
    this.lookingSince = null;
    if (status === 'connecting' && this.attempt) this.attempt.seen = true;
    if (isUp(status)) {
      this.attempt = null;
      if (!wasUp) this.watch = beginWatch(this.options.now());
    }
    if (isDown(status)) {
      this.stoppingSince = null;
      // Before "connecting", iOS also reports the end of an older tunnel.
      if (this.attempt?.seen) this.attemptFailed();
    }
    this.show();
  }

  private setReading(reading: TunnelStats): void {
    this.wake();
    this.watch = withReading(this.watch, reading, this.options.now());
    this.show();
  }

  /** iOS stops an app that is not on the screen. What it saw before is old then. */
  private wake(): void {
    const now = this.options.now();
    if (now - this.awakeAt > REKEY_TIMEOUT_MS) {
      this.watch = beginWatch(now);
      this.lookingSince = now;
    }
    this.awakeAt = now;
  }

  private beat(): void {
    this.wake();
    const now = this.options.now();
    if (this.isOverdue()) this.lookingSince ??= now;
    if (this.lookingSince !== null) {
      // iOS has been silent for so long that its last word counts no more.
      if (now - this.lookingSince >= REKEY_TIMEOUT_MS) this.status = null;
      void this.look();
    }
    this.askIfDue();
    this.show();
  }

  private askIfDue(): void {
    const now = this.options.now();
    if (!isUp(this.status) || this.stoppingSince !== null || !isAskDue(this.watch, now)) return;
    this.watch = { ...this.watch, askedAt: now };
    this.options.control.ask();
  }

  /** Asks iOS about the tunnel. */
  private async look(): Promise<void> {
    const events = this.statusEvents;
    try {
      const status = await this.options.control.getStatus();
      // An event that came meanwhile is newer than this answer.
      if (events !== this.statusEvents) return;
      this.setStatus(status);
      // Only now is it sure that an order had no effect.
      if (this.isOverdue()) this.orderFailed();
    } catch {
      // While the app was awake, events have told it every change. Otherwise the old
      // word is worth nothing.
      if (this.lookingSince !== null) this.status = null;
    }
    this.show();
  }

  /** iOS took an order, and nothing has come of it for too long. */
  private isOverdue(): boolean {
    const since =
      this.stoppingSince ?? (isDown(this.status) ? this.attempt?.startedAt : undefined) ?? null;
    return since !== null && this.options.now() - since >= SILENCE_LIMIT_MS;
  }

  private orderFailed(): void {
    if (this.stoppingSince === null) return this.attemptFailed();
    this.stoppingSince = null;
    this.options.onProblem('could-not-switch-off');
  }

  private attemptFailed(): void {
    this.attempt = null;
    this.options.onProblem('could-not-connect');
  }

  private show(): void {
    const view: TunnelView = {
      state: this.state(),
      sentBytes: this.watch.last?.sent ?? 0,
      receivedBytes: this.watch.last?.received ?? 0,
    };
    const { view: old } = this;
    if (
      view.state === old.state &&
      view.sentBytes === old.sentBytes &&
      view.receivedBytes === old.receivedBytes
    ) {
      return;
    }
    this.view = view;
    this.options.onView(view);
  }

  private state(): TunnelState {
    const now = this.options.now();
    if (this.status === null) {
      return now - (this.lookingSince ?? now) >= SILENCE_LIMIT_MS ? 'UNREADABLE' : 'READING';
    }
    if (this.stoppingSince !== null) return 'DISCONNECTING';
    if (this.attempt && isDown(this.status)) return 'CONNECTING';
    return tunnelState(this.status, judge(this.watch, now));
  }
}
