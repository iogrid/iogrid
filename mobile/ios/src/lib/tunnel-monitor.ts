/**
 * Follows the tunnel for the main screen: takes what iOS says about it and the counters
 * of the extension, asks a question through it when they show no answer, and reports one
 * state to show. Nothing here needs our server.
 *
 * No React and no native import: the native module is handed in, so jest drives it.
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
} from '@/lib/tunnel-watch';

const BEAT_MS = 1_000;

export type TunnelProblem = 'could-not-connect' | 'could-not-switch-off';

export interface TunnelView {
  state: TunnelState;
  sentBytes: number;
  receivedBytes: number;
}

export const TUNNEL_OFF: TunnelView = { state: 'OFF', sentBytes: 0, receivedBytes: 0 };

export interface TunnelMonitorOptions {
  control: Pick<
    typeof TunnelControl,
    'getStatus' | 'onStatusChange' | 'onStatsUpdate' | 'stopTunnel' | 'ask'
  >;
  onView: (view: TunnelView) => void;
  onProblem: (problem: TunnelProblem) => void;
}

const isUp = (status: TunnelStatus) => status === 'connected' || status === 'reasserting';
const isDown = (status: TunnelStatus) =>
  status === 'disconnected' || status === 'invalid' || status === 'unknown';

export class TunnelMonitor {
  private status: TunnelStatus = 'disconnected';
  private statusEvents = 0;
  private watch = beginWatch(Date.now());
  private view = TUNNEL_OFF;
  private lastBeat = Date.now();
  /** The person tapped Connect, and the tunnel is not up yet. */
  private attempt: { startedAt: number | null; seen: boolean } | null = null;
  /** The person switched off, and the tunnel is not down yet. */
  private stoppingSince: number | null = null;

  constructor(private readonly options: TunnelMonitorOptions) {}

  /** Starts following. Returns what ends it. */
  start(): () => void {
    const { control } = this.options;
    const status = control.onStatusChange((event) => {
      this.statusEvents += 1;
      this.setStatus(event.status);
    });
    const stats = control.onStatsUpdate((reading) => this.setReading(reading));
    const timer = setInterval(() => this.beat(), BEAT_MS);
    this.lastBeat = Date.now();
    // The VPN outlives the app: it may be up since long before this start.
    void this.readStatus();
    return () => {
      status.remove();
      stats.remove();
      clearInterval(timer);
    };
  }

  /** The person tapped Connect: a home is being asked for. */
  connectBegins(): void {
    this.attempt = { startedAt: null, seen: false };
    this.show();
  }

  /** iOS took the order to start the tunnel. */
  connectOrdered(): void {
    if (this.attempt) this.attempt.startedAt = Date.now();
  }

  /** The attempt ended before iOS was asked to start anything. */
  connectEnds(): void {
    this.attempt = null;
    this.show();
  }

  async switchOff(): Promise<void> {
    this.stoppingSince = Date.now();
    this.show();
    try {
      await this.options.control.stopTunnel();
    } catch {
      this.switchOffFailed();
    }
    await this.readStatus();
  }

  private setStatus(status: TunnelStatus): void {
    const wasUp = isUp(this.status);
    this.status = status;
    if (status === 'connecting' && this.attempt) this.attempt.seen = true;
    if (isUp(status)) {
      this.attempt = null;
      if (!wasUp) this.watch = beginWatch(Date.now());
    }
    if (isDown(status)) {
      const stopped = this.stoppingSince !== null;
      this.stoppingSince = null;
      // Before "connecting", iOS also reports the end of an older tunnel.
      if (this.attempt?.seen) this.attemptFailed(stopped);
    }
    this.show();
  }

  private setReading(reading: TunnelStats): void {
    if (!isUp(this.status)) return;
    this.watch = withReading(this.watch, reading);
    this.askIfDue();
    this.show();
  }

  private beat(): void {
    const now = Date.now();
    // iOS stops an app that is not on the screen. What was seen before is old then.
    if (now - this.lastBeat > REKEY_TIMEOUT_MS) {
      this.watch = beginWatch(now);
      void this.readStatus();
    }
    this.lastBeat = now;

    const startedAt = this.attempt?.startedAt ?? null;
    if (startedAt !== null && isDown(this.status) && now - startedAt >= SILENCE_LIMIT_MS) {
      this.attemptFailed(false);
    }
    if (this.stoppingSince !== null && now - this.stoppingSince >= SILENCE_LIMIT_MS) {
      this.switchOffFailed();
    }
    this.askIfDue();
    this.show();
  }

  private askIfDue(): void {
    const now = Date.now();
    if (!isUp(this.status) || this.stoppingSince !== null || !isAskDue(this.watch, now)) return;
    this.watch = { ...this.watch, askedAt: now };
    this.options.control.ask();
  }

  private attemptFailed(byThePerson: boolean): void {
    this.attempt = null;
    if (!byThePerson) this.options.onProblem('could-not-connect');
  }

  private switchOffFailed(): void {
    this.stoppingSince = null;
    this.options.onProblem('could-not-switch-off');
  }

  private async readStatus(): Promise<void> {
    const events = this.statusEvents;
    try {
      const status = await this.options.control.getStatus();
      // An event that came meanwhile is newer than this answer.
      if (events === this.statusEvents) this.setStatus(status);
    } catch {
      // iOS could not read its VPN settings; its events still come.
    }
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
    if (this.stoppingSince !== null) return 'DISCONNECTING';
    if (this.attempt && isDown(this.status)) return 'CONNECTING';
    return tunnelState(this.status, judge(this.watch, Date.now()));
  }
}
