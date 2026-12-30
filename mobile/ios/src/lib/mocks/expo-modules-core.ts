// Jest mock for `expo-modules-core`.
//
// The app asks it for one native module, TunnelControl. This one plays a phone and the
// home of its VPN, with WireGuard's real message sizes and timers, and speaks as the Swift
// module does: the same functions, the same names in its events. The app's own wrapper
// (modules/TunnelControl/src/index.ts) stays in between.

type Listener = (event: Record<string, unknown>) => void;

/**
 * How the home behaves.
 *  - passes: packets go to the internet and answers come back.
 *  - drops:  it takes the packets and answers WireGuard, but passes nothing on.
 *  - gone:   nothing comes back at all.
 */
export type Home = 'passes' | 'drops' | 'gone';

class PlayedVpn {
  status = 'disconnected';
  home: Home = 'passes';
  /** Without a network WireGuard is off and gives no readings. */
  network = true;
  /** Bytes the phone's other apps send in each second. */
  traffic = 0;
  /** The phone has sent a last packet that needs no answer, after each answer. */
  lastWord = false;
  loseQuestions = 0;
  questions = 0;
  stops = 0;
  /** The last error with which a tunnel ended, as iOS keeps it. */
  endReason: { domain: string; code: number; text: string } | null = null;
  /** The configurations of the tunnels iOS was asked to start. */
  started: Record<string, string>[] = [];

  private slept = 0;
  private sent = 0;
  private received = 0;
  private handshakeAt = 0;
  /** The same, by the time of day, which a person can set. */
  private handshakeUnix = 0;
  private triedAt = 0;
  private keepaliveAt = 0;
  private waiting: string[] = [];
  private listeners: [string, Listener][] = [];

  /** The clock that only runs forward. */
  now = () => performance.now() + this.slept;

  /**
   * iOS stops the app for a while: time passes, and none of its timers runs. WireGuard
   * goes on: with traffic of any kind the phone starts a handshake every two minutes.
   */
  sleep(ms: number) {
    this.slept += ms;
    if (this.status !== 'connected' || !this.network) return;
    const handshakes = Math.floor(ms / 120_000);
    this.sent += handshakes * 148;
    if (this.home !== 'gone') this.received += handshakes * 92;
  }

  listen(name: string, listener: Listener) {
    const entry: [string, Listener] = [name, listener];
    this.listeners.push(entry);
    return { remove: () => void (this.listeners = this.listeners.filter((l) => l !== entry)) };
  }

  get listening(): number {
    return this.listeners.length;
  }

  send(name: string, event: Record<string, unknown>) {
    for (const [wanted, listener] of this.listeners) if (wanted === name) listener(event);
  }

  up() {
    this.sent = 148;
    this.received = 0;
    this.shakeHands();
    this.report('connected');
  }

  report(status: string) {
    this.status = status;
    this.send('status', { status });
  }

  networkBack() {
    this.network = true;
    this.sent = 148;
    this.received = 0;
    this.shakeHands();
  }

  private shakeHands() {
    this.received += 92;
    this.handshakeAt = this.now();
    this.handshakeUnix = Math.floor(Date.now() / 1000);
  }

  /** One second of WireGuard, then the reading the app gets. */
  second() {
    const now = this.now();
    if (this.status !== 'connected' || !this.network) {
      this.waiting = [];
      return;
    }
    if (now - this.handshakeAt >= 120_000 && now - this.triedAt >= 5_000) {
      this.triedAt = now;
      this.sent += 148;
      if (this.home !== 'gone') this.shakeHands();
    }
    const packets = this.waiting;
    this.waiting = [];
    if (this.traffic) packets.push('traffic');
    if (now - this.handshakeAt <= 180_000) {
      for (const packet of packets) {
        this.sent += packet === 'traffic' ? this.traffic : 96;
        if (packet === 'last word') continue;
        if (this.home === 'passes') {
          this.received += packet === 'traffic' ? 4 * this.traffic : 104;
          if (this.lastWord) this.waiting.push('last word');
        } else if (this.home === 'drops' && now - this.keepaliveAt >= 10_000) {
          this.keepaliveAt = now;
          this.received += 32;
        }
      }
    }
    this.send('stats', this.reading());
  }

  /** What the tunnel answers when the native module asks it for its counters now. */
  reading() {
    return {
      session_id: 'session',
      bytes_sent: this.sent,
      bytes_received: this.received,
      path_latency_ms: -1,
      handshake_age_seconds: Math.max(Math.floor(Date.now() / 1000) - this.handshakeUnix, 0),
      captured_at_unix_ms: Date.now(),
    };
  }

  /** What the Swift module offers. A test may put another function in place of one. */
  native = {
    getStatus: async () => this.status,
    ensureDeviceKeypair: async () => 'public key of the phone',
    startTunnel: async (config: Record<string, string>) => {
      this.started.push(config);
      this.report('connecting');
    },
    stopTunnel: async () => {
      this.stops += 1;
      this.report('disconnecting');
      this.report('disconnected');
    },
    whyItEnded: async () => this.endReason,
    ask: () => {
      this.questions += 1;
      if (this.loseQuestions > 0) this.loseQuestions -= 1;
      else this.waiting.push('question');
    },
  };
}

export let vpn = new PlayedVpn();

/** A new phone for each test. */
export function __reset() {
  vpn = new PlayedVpn();
}

export function requireNativeModule(name: string): unknown {
  if (name !== 'TunnelControl') throw new Error(`no such native module: ${name}`);
  return new Proxy({}, { get: (_, wanted) => (vpn.native as Record<PropertyKey, unknown>)[wanted] });
}

export class EventEmitter {
  addListener(name: string, listener: Listener) {
    return vpn.listen(name, listener);
  }
}
