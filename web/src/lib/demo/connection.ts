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
/** So often the page looks whether something has come. */
const LOOK_EVERY = 50;
/** Nobody has looked for longer: the browser had stopped the page, as a phone does behind another app. What came meanwhile is not read yet. */
const STOOD = 1_000;
/** After so long without a word it asks whether it still gets through: a line that breaks says nothing by itself. */
const ASK_AFTER = 300;
/** And now and then all the same: so it knows how long an answer takes. */
const ASK_EVERY = 5_000;
/** An answer comes within a few round trips, and never is anybody called dead sooner than after the first of these, or later than the second. */
const PATIENCE = { least: 400, most: 4_000 };
/** So many times as long before the first picture is there: it is a whole one, and all answers wait behind it. */
const FIRST_PICTURE = 4;
/** One that could not be opened is tried again after so long. */
const SPARE_AGAIN = 1_000;
/** After so long without a word he reads that there is no connection. */
const QUIET = 3_000;
/** And after so long this connection is given up, whatever comes of the other one. */
const DEAD = 6_000;
/**
 * What must not get lost in a line that is only slow. A second connection would leave it behind in the first one, and nobody would see that
 * a letter is missing. So as long as the relay has not said that it has read all of it, the page waits for the first one. A finger is
 * different: whoever sees that nothing has happened touches again.
 */
const KEPT: ReadonlySet<string> = new Set<ToServer["t"]>(["text", "key", "button", "rotate", "restart", "link"]);
/** So much may lie in the browser before fingers that move are left out. */
const PILE = 32 << 10;

/**
 * The visitor's end of a demo. It connects again by itself until the demo is over, the key
 * is not known, or the page is open somewhere else.
 *
 * Whoever walks out of his Wi-Fi has a connection that is dead, and no browser says so. So the page asks, and when no answer comes it opens a
 * second connection beside the first (the idea of RFC 8305): whichever speaks first is the one that goes on.
 */
export class Connection {
  private socket?: WebSocket;
  /** Another one beside it, that is not open yet. */
  private spare?: WebSocket;
  private spareFailed = 0;
  /** So many of them in a row have taken the place of one that was there. */
  private spares = 0;
  private timer?: ReturnType<typeof setTimeout>;
  private limit?: ReturnType<typeof setTimeout>;
  private looks?: ReturnType<typeof setInterval>;
  /** Gives up the connection that there is. */
  private drop?: () => void;
  private hidden?: number;
  private tries = 0;
  /** Whether this relay answers when it is asked. An older one does not, and is there all the same. */
  private answers = false;
  /** Asks this relay now. */
  private ask?: () => void;
  /** How long an answer takes, in milliseconds, and by how much that changes (RFC 6298). */
  private round = 0;
  private spread = 0;
  /** How many things that must not get lost went into this connection. */
  private typed = 0;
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
    network()?.addEventListener("change", this.doubt);
    this.connect();
  }

  stop(): void {
    this.stopped = true;
    clearTimeout(this.timer);
    clearTimeout(this.limit);
    clearInterval(this.looks);
    window.removeEventListener("online", this.now);
    window.removeEventListener("offline", this.off);
    document.removeEventListener("visibilitychange", this.now);
    network()?.removeEventListener("change", this.doubt);
    this.leaves();
    this.socket?.close(1000);
    this.socket = undefined;
  }

  send(m: ToServer): void {
    const s = this.socket;
    if (s?.readyState !== WebSocket.OPEN) return;
    if (m.t === "touch" && m.phase === "move" && s.bufferedAmount > PILE) return;
    s.send(JSON.stringify(m));
    if (KEPT.has(m.t)) this.typed++;
  }

  /** The direct way has died, or the browser has another network: perhaps this one is dead, too. */
  readonly doubt = () => this.ask?.();

  /** A phone that wakes up need not wait for the next try, or until it notices that the line is dead. */
  private readonly now = () => {
    if (document.visibilityState !== "visible") {
      this.hidden ??= Date.now();
      return;
    }
    const slept = this.hidden !== undefined && Date.now() - this.hidden > SLEPT;
    this.hidden = undefined;
    if (this.timer === undefined && !slept) return this.doubt();
    clearTimeout(this.timer);
    const old = this.socket;
    this.connect(); // the server takes the newer one
    old?.close(1000);
  };

  /** The browser knows it before the socket does, which would wait for minutes. */
  private readonly off = () => this.drop?.();

  private connect(): void {
    this.timer = undefined;
    this.leaves();
    const s = this.dial();
    this.takes(s);
    s.onopen = () => this.begins(s);
  }

  private dial(): WebSocket {
    const s = new WebSocket(this.url, PROTOCOL);
    s.binaryType = "arraybuffer";
    return s;
  }

  /** The first words on a connection. Nothing secret is in the address or the protocol: both end up in logs. */
  private begins(s: WebSocket): void {
    clearTimeout(this.limit);
    s.send(JSON.stringify({ t: "view", key: this.key } satisfies ToServer));
    // The phone shows his time. Each time anew: he may have travelled, and the relay may be another one.
    const name = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (name) s.send(JSON.stringify({ t: "zone", name } satisfies ToServer));
  }

  /** Nobody waits for the second connection any more. */
  private leaves(): void {
    const s = this.spare;
    if (!s) return;
    this.spare = undefined;
    s.onopen = s.onclose = s.onerror = null;
    s.close();
  }

  /** Opens a second one. Until it is open the first may still say something, and then goes on. */
  private second(): void {
    const s = this.dial();
    this.spare = s;
    s.onclose = () => {
      if (this.spare !== s) return;
      this.spare = undefined;
      this.spareFailed = Date.now();
    };
    s.onopen = () => {
      if (this.spare !== s) return;
      this.spare = undefined;
      this.spares++;
      const old = this.socket;
      this.takes(s);
      old?.close(1000); // the server takes the newer one anyway
      this.begins(s);
    };
  }

  private patience(proven: boolean): number {
    const usual = Math.max(PATIENCE.least, 2 * this.round + 4 * this.spread) * (proven ? 1 : FIRST_PICTURE);
    return Math.min(PATIENCE.most, usual * 2 ** Math.min(this.spares, 3));
  }

  /** From here on s is the connection. */
  private takes(s: WebSocket): void {
    clearInterval(this.looks);
    clearTimeout(this.limit);
    this.ask = undefined;
    this.on.anew();
    this.socket = s;
    /** When the last word came, and since when a question has no answer. */
    let word = Date.now();
    let asked: number | undefined;
    let last = word;
    let answered = false;
    /** A picture has come through this one, or a second answer. The first answer says little: it overtakes the first picture. */
    let proven = false;
    const proves = () => {
      proven = true;
      if (answered) this.spares = 0; // an older relay sends pictures and no answers
    };
    let quiet = false;
    let looked = word;
    /** So many of what he typed are known to be there, and will be with the next answer. */
    let there = 0;
    let soon = 0;
    this.typed = 0;
    s.onmessage = (e: MessageEvent<string | ArrayBuffer>) => {
      if (this.socket !== s) return;
      if (quiet) this.on.link("open", 0);
      quiet = false;
      this.leaves();
      word = Date.now();
      if (typeof e.data !== "string") {
        proves();
        const p = readPicture(e.data);
        if (p) this.on.picture(p);
        return;
      }
      const m = readMessage(e.data);
      if (m?.t === "line") {
        const another = answered;
        this.answers = answered = true;
        if (another || proven) proves();
        if (asked !== undefined) {
          this.took(word - asked);
          there = soon;
        }
        asked = undefined;
        this.on.message(m);
        return;
      }
      if (!m) return;
      if (m.t === "demo") {
        // The first answer to the key: from here on it works.
        this.tries = 0;
        this.on.link("open", 0);
        clearInterval(this.looks);
        looked = word;
        this.looks = setInterval(look, LOOK_EVERY);
        this.ask = ask;
        ask();
      }
      this.on.message(m);
    };
    const ask = () => {
      if (asked !== undefined || document.visibilityState !== "visible") return;
      asked = last = Date.now();
      soon = this.typed;
      this.send({ t: "line" });
    };
    const look = () => {
      const now = Date.now();
      // Nobody sees it, and the browser lets such a page run only now and then.
      const stood = now - looked > STOOD;
      looked = now;
      if (stood || document.visibilityState !== "visible") {
        word = now;
        asked = undefined;
        return;
      }
      if (now - word >= ASK_AFTER || now - last >= ASK_EVERY || there < this.typed) ask();
      if (!this.answers || asked === undefined) return;
      if (now - word >= DEAD) {
        this.answers = answered;
        this.drop?.();
        return;
      }
      if (!quiet && now - word >= QUIET) {
        quiet = true;
        this.on.link("quiet", 0);
      }
      // Not one answer on this connection: it may have come to an older relay, and that is the same behind the next one.
      if (!this.spare && there === this.typed && (answered || this.spares === 0) && now - Math.max(asked, word) >= this.patience(proven) && now - this.spareFailed >= SPARE_AGAIN)
        this.second();
    };
    const gone = (code: number) => {
      if (this.socket !== s || this.stopped) return;
      this.socket = undefined;
      this.drop = undefined;
      this.ask = undefined;
      this.leaves();
      clearTimeout(this.limit);
      clearInterval(this.looks);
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

  private took(ms: number): void {
    if (this.round === 0) [this.round, this.spread] = [ms, ms / 2];
    else {
      this.spread += (Math.abs(ms - this.round) - this.spread) / 4;
      this.round += (ms - this.round) / 8;
    }
  }
}

/** What the browser says about its network. Chrome and its kin on a phone tell when it is another one; the others do not. */
const network = (): EventTarget | undefined => (navigator as { connection?: EventTarget }).connection;
