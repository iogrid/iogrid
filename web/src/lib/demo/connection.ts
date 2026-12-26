import { CLOSE, PROTOCOL, readMessage, readPicture, type FromServer, type Picture, type ToServer } from "./protocol";

export interface Handlers {
  message(m: FromServer): void;
  picture(p: Picture): void;
  /** What was said in the last connection does not hold any more. */
  anew(): void;
  /** `tries` is how often in a row it did not work. "quiet": there is a connection, and nothing comes through it. */
  link(state: "open" | "quiet" | "lost", tries: number): void;
  closed(why: "over" | "unknown" | "elsewhere"): void;
}

const FIRST_WAIT = 500;
const LONGEST_WAIT = 8_000;
/** A phone that comes from one net into another can wait for minutes without a word. */
const OPEN_WITHIN = 10_000;
/** A page that was away for longer may have a connection that is dead, and nobody has told it. */
const SLEPT = 20_000;
/** So often the page asks whether it still gets through. A line that breaks says nothing by itself. */
const ASK_EVERY = 1_500;
/** After so many questions without a word the page takes nothing more: it would arrive much later. */
const QUIET = 2;
/** After so many it connects again. */
const DEAD = 4;
/** So much may lie in the browser before fingers that move are left out. */
const PILE = 32 << 10;

/**
 * The visitor's end of a demo. It connects again by itself until the demo is over, the key
 * is not known, or the page is open somewhere else.
 */
export class Connection {
  private socket?: WebSocket;
  private timer?: ReturnType<typeof setTimeout>;
  private limit?: ReturnType<typeof setTimeout>;
  private asks?: ReturnType<typeof setInterval>;
  /** Gives up the connection that there is. */
  private drop?: () => void;
  private hidden?: number;
  private tries = 0;
  /** Whether this relay answers when it is asked. An older one does not, and is there all the same. */
  private answers = false;
  private stopped = false;

  constructor(
    private readonly url: string,
    private readonly key: string,
    private readonly on: Handlers,
  ) {}

  start(): void {
    window.addEventListener("online", this.now);
    window.addEventListener("offline", this.off);
    document.addEventListener("visibilitychange", this.now);
    this.connect();
  }

  stop(): void {
    this.stopped = true;
    clearTimeout(this.timer);
    clearTimeout(this.limit);
    clearInterval(this.asks);
    window.removeEventListener("online", this.now);
    window.removeEventListener("offline", this.off);
    document.removeEventListener("visibilitychange", this.now);
    this.socket?.close(1000);
    this.socket = undefined;
  }

  send(m: ToServer): void {
    const s = this.socket;
    if (s?.readyState !== WebSocket.OPEN) return;
    if (m.t === "touch" && m.phase === "move" && s.bufferedAmount > PILE) return;
    s.send(JSON.stringify(m));
  }

  /** A phone that wakes up need not wait for the next try, or until it notices that the line is dead. */
  private readonly now = () => {
    if (document.visibilityState !== "visible") {
      this.hidden ??= Date.now();
      return;
    }
    const slept = this.hidden !== undefined && Date.now() - this.hidden > SLEPT;
    this.hidden = undefined;
    if (this.timer === undefined && !slept) return;
    clearTimeout(this.timer);
    const old = this.socket;
    this.connect(); // the server takes the newer one
    old?.close(1000);
  };

  /** The browser knows it before the socket does, which would wait for minutes. */
  private readonly off = () => this.drop?.();

  private connect(): void {
    this.timer = undefined;
    clearInterval(this.asks);
    this.on.anew();
    /** Questions since the last word. */
    let asked = 0;
    let answered = false;
    const s = new WebSocket(this.url, PROTOCOL);
    this.socket = s;
    s.binaryType = "arraybuffer";
    // Nothing secret is in the address or the protocol: both end up in logs.
    s.onopen = () => {
      clearTimeout(this.limit);
      s.send(JSON.stringify({ t: "view", key: this.key } satisfies ToServer));
      // The phone shows his time. Each time anew: he may have travelled, and the relay may be another one.
      const name = Intl.DateTimeFormat().resolvedOptions().timeZone;
      if (name) s.send(JSON.stringify({ t: "zone", name } satisfies ToServer));
    };
    s.onmessage = (e: MessageEvent<string | ArrayBuffer>) => {
      if (this.socket !== s) return;
      if (this.answers && asked >= QUIET) this.on.link("open", 0);
      asked = 0;
      if (typeof e.data !== "string") {
        const p = readPicture(e.data);
        if (p) this.on.picture(p);
        return;
      }
      const m = readMessage(e.data);
      if (!m) return;
      if (m.t === "line") {
        this.answers = answered = true;
        return;
      }
      if (m.t === "demo") {
        // The first answer to the key: from here on it works.
        this.tries = 0;
        this.on.link("open", 0);
        clearInterval(this.asks);
        this.asks = setInterval(ask, ASK_EVERY);
      }
      this.on.message(m);
    };
    const ask = () => {
      // Nobody sees it, and the browser lets such a page run only now and then.
      if (document.visibilityState !== "visible") asked = 0;
      else if (this.answers && asked >= DEAD) {
        // Not one answer on this connection: it may have come to an older relay, and that is not asked twice.
        this.answers = answered;
        this.drop?.();
      } else {
        if (this.answers && asked === QUIET) this.on.link("quiet", 0);
        this.send({ t: "line" });
        asked++;
      }
    };
    const gone = (code: number) => {
      if (this.socket !== s || this.stopped) return;
      this.socket = undefined;
      this.drop = undefined;
      clearTimeout(this.limit);
      clearInterval(this.asks);
      this.on.anew();
      const why = ({ [CLOSE.over]: "over", [CLOSE.unknown]: "unknown", [CLOSE.replaced]: "elsewhere" } as const)[code as 1000];
      if (why) {
        this.stop();
        this.on.closed(why);
        return;
      }
      this.tries++;
      const wait = Math.min(FIRST_WAIT * 2 ** (this.tries - 1), LONGEST_WAIT);
      // Not all pages at once after a roll-out.
      this.timer = setTimeout(() => this.connect(), wait * (0.5 + Math.random() / 2));
      this.on.link("lost", this.tries);
    };
    s.onclose = (e) => gone(e.code);
    this.drop = () => {
      gone(1006);
      s.close();
    };
    this.limit = setTimeout(this.drop, OPEN_WITHIN);
  }
}
