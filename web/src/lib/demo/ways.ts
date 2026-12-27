import { Line } from "./line";
import type { Does, FromServer, Offer, ToServer } from "./protocol";

/** Where the pictures come from. "both": a direct way is tried, and the relay still brings them. */
export type Route = "relay" | "both" | "direct";

/** From the first word to the first picture. */
const PICTURE_WITHIN = 10_000;
/**
 * After a direct way that had worked the next one is tried at once: he has another network, or his was gone for a moment. After one that
 * had worked for less than STEADY it waits longer, and longest after a try that came to nothing.
 */
const STEADY = 10_000;
const AGAIN_AFTER = 5_000;
const AGAIN_AFTER_NOTHING = 60_000;
/** So long the device keeps its end of a line that has lost its way, and a little more (demo-device, internal/direct). */
const KEPT_FOR = 28_000;
/** So many tries count in one connection to the relay. */
const TRIES = 10;

const DOES: ReadonlySet<string> = new Set<Does["t"]>(["touch", "text", "key", "button", "rotate", "restart", "link"]);
const isDoes = (m: ToServer): m is Does => DOES.has(m.t);

interface Try {
  id: number;
  /** So many things he has done since the device has answered. */
  done: number;
  /** Since when he sees pictures that come directly. */
  worked?: number;
  line?: Line;
  /** The try that has made the line, when it is an older one. */
  made?: number;
}

/** A line whose way is gone. */
interface Kept {
  line: Line;
  made: number;
}

/**
 * Both ways to the device: through the relay, where everything begins, and directly, where
 * the networks let it (docs/contracts/demo-v1, "The direct way"; ADR 0006, section 12).
 * While a direct way is tried or in use, what the visitor does goes over both, with the same
 * number, and the device does it once. So nothing is lost when one of them dies.
 */
export class Ways {
  /** The STUN servers. Not there: the relay has not said that there may be a direct way. */
  private stun?: string[];
  /** A picture has come through this connection. */
  private pictures = false;
  private tries = 0;
  private last = 0;
  private now?: Try;
  private kept?: Kept;
  private keeps?: ReturnType<typeof setTimeout>;
  private notBefore = 0;
  private timer?: ReturnType<typeof setTimeout>;
  private able: boolean;

  /** `wanted`: the visitor lets the machine see his address. */
  constructor(
    private readonly video: HTMLVideoElement,
    private readonly relay: (m: ToServer) => void,
    private readonly goes: (route: Route) => void,
    wanted: boolean,
    /** The direct way is silent: his network may be gone, and the way to the relay with it. */
    private readonly doubts: () => void = () => {},
  ) {
    this.able = wanted && typeof RTCPeerConnection !== "undefined";
    document.addEventListener("visibilitychange", this.begin);
  }

  close(): void {
    this.able = false;
    document.removeEventListener("visibilitychange", this.begin);
    this.end();
    this.forgets();
    clearTimeout(this.timer);
  }

  /**
   * All that the page has to say goes through here. It counts only once the device has answered:
   * if the relay has dropped the word for the try, the device still counts in the last one, and
   * would take a 1 for something that it has done.
   */
  send(m: ToServer): void {
    const { now } = this;
    if (now?.line && isDoes(m)) {
      m = { ...m, n: ++now.done };
      // In a line that goes on something of the try before may still be on its way.
      now.line.send(JSON.stringify(now.made ? { ...m, try: now.id } : m));
    }
    this.relay(m);
  }

  /** What the relay says of the ways. */
  message(m: FromServer): void {
    if (m.t === "ways") {
      this.stun = m.direct ? m.stun : undefined;
      if (m.direct) this.begin();
      else {
        this.end();
        this.forgets();
      }
      return;
    }
    const { now } = this;
    if (!now || !("try" in m) || m.try !== now.id) return;
    if (m.t === "offer" && !now.line) this.answer(now, m);
    else if (m.t === "candidate") now.line?.place(m);
    else if (m.t === "way" && m.way === "relay") this.end(false);
  }

  /** A picture of the relay is there. */
  picture(): void {
    if (this.pictures) return;
    this.pictures = true;
    this.begin();
  }

  /** The connection to the relay has ended or is a new one: for the device he is another visitor. And perhaps he has another network. */
  anew(): void {
    this.stun = undefined;
    this.pictures = false;
    this.tries = 0;
    this.end(false);
    clearTimeout(this.timer);
    this.notBefore = 0;
  }

  private readonly begin = () => {
    // In a tab that is not seen no video shows its picture.
    if (!this.able || !this.stun || !this.pictures || this.now || this.tries === TRIES || document.visibilityState !== "visible") return;
    clearTimeout(this.timer);
    const wait = this.notBefore - Date.now();
    if (wait > 0) {
      this.timer = setTimeout(this.begin, wait);
      return;
    }
    this.tries++;
    this.now = { id: ++this.last, done: 0 };
    this.relay({ t: "direct", try: this.last, ...(this.kept && { goes_on: this.kept.made }) });
    this.timer = setTimeout(() => this.end(), PICTURE_WITHIN);
    this.goes("both");
  };

  private answer(now: Try, offer: Offer): void {
    const { kept } = this;
    // A line that is not the one of this try has nothing to say any more: it is closed, or it rests.
    const on = {
      seen: () => {
        clearTimeout(this.timer);
        now.worked = Date.now();
        this.relay({ t: "way", try: now.id, way: "direct" });
        this.goes("direct");
      },
      broken: (never: boolean) => {
        this.able &&= !never;
        if (this.now === now) {
          this.end();
          this.doubts();
        } else if (this.kept?.line === now.line) this.forgets();
      },
    };
    if (kept && offer.goes_on === kept.made) {
      clearTimeout(this.keeps);
      this.kept = undefined;
      now.line = kept.line;
      now.made = kept.made;
      kept.line.goOn(now.id, offer, on);
      return;
    }
    this.forgets(); // the device does not know it any more, or never could go on with one
    try {
      now.line = new Line(now.id, offer, this.stun!, this.video, this.relay, on);
    } catch {
      // WebRTC is switched off here, or it takes none of these servers.
      this.able = false;
      this.end();
    }
  }

  private readonly forgets = () => {
    clearTimeout(this.keeps);
    this.kept?.line.close();
    this.kept = undefined;
  };

  /** Back to the relay. `say`: the device does not know it yet. */
  private end(say = true): void {
    const { now } = this;
    if (!now) return;
    this.now = undefined;
    clearTimeout(this.timer);
    if (say) this.relay({ t: "way", try: now.id, way: "relay" });
    this.goes("relay"); // before the line is closed: the video still has the last picture
    const { line, worked } = now;
    if (line && (worked || now.made) && this.able) {
      line.rest();
      this.forgets();
      this.kept = { line, made: now.made ?? now.id };
      this.keeps = setTimeout(this.forgets, KEPT_FOR);
    } else line?.close();
    const steady = worked !== undefined && Date.now() - worked >= STEADY;
    const again = worked !== undefined || document.visibilityState !== "visible"; // or nobody could see whether it does
    this.notBefore = Date.now() + (steady ? 0 : again ? AGAIN_AFTER : AGAIN_AFTER_NOTHING);
    this.begin();
  }
}
