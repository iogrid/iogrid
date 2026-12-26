/**
 * Stands in for the relay and the device, as far as the page sees them (docs/contracts/demo-v1).
 * The relay is this class: it sends the recording of the made-up device. The device's end of
 * the direct way is a page in a second browser, with a picture of its own, in other colours:
 * so a test sees which way the picture on the glass has come.
 */
import { readFileSync } from "node:fs";
import path from "node:path";

import { chromium, type Browser, type BrowserServer, type Page, type WebSocketRoute } from "@playwright/test";

import type { Candidate, Does, End, FromServer, Hello, ToServer } from "../../src/lib/demo/protocol";

const root = path.resolve(__dirname, "../../..");

/** The bar at the top of the picture, before a finger went up and after it. The relay's: record.mjs. */
export const BARS = {
  relay: ["66,87,245", "18,128,92"],
  direct: ["200,30,90", "230,150,20"],
} as const;

interface Part {
  name: string;
  codec: string;
  width: number;
  height: number;
  frames: Buffer[];
}

function recording(): Part[] {
  const file = readFileSync(path.join(root, "coordinator/services/demo-gateway/testdata/recording.bin"));
  let at = file.indexOf("\n") + 1;
  const head = JSON.parse(file.subarray(0, at).toString()) as (Part & { sizes: number[] })[];
  return head.map((p) => ({ ...p, frames: p.sizes.map((n) => file.subarray(at, (at += n))) }));
}
const parts = recording();

const contract = JSON.parse(readFileSync(path.join(root, "docs/contracts/demo-v1/vectors.json"), "utf8")) as { sdp: { answer: { sdp: string[] } } };

interface Device {
  begin(id: number): Promise<void>;
  answer(end: End): Promise<void>;
  place(line: string): Promise<void>;
  end(id: number, say?: boolean): void;
  show(bar: string, wide: boolean): void;
}
type InPage = { device: Device; say(m: object): void; did(m: object): void };

/** Runs in the second browser. */
function makeDevice({ answer, bar }: { answer: string[]; bar: string }) {
  const { say, did } = globalThis as unknown as InPage;
  const canvas = document.createElement("canvas");
  document.body.append(canvas);
  const g = canvas.getContext("2d")!;
  Object.assign(canvas, { width: 402, height: 874 });
  let color = bar;
  let turn = 0;
  const draw = () => {
    const { width: w, height: h } = canvas;
    g.fillStyle = "#FFFFFF";
    g.fillRect(0, 0, w, h);
    g.fillStyle = `rgb(${color})`;
    g.fillRect(0, 0, w, h * 0.16);
    g.beginPath();
    g.arc(w / 2 + Math.cos((turn += 0.1)) * 60, h * 0.63 + Math.sin(turn) * 24, 18, 0, 2 * Math.PI);
    g.fill();
  };
  setInterval(draw, 33);
  const [track] = canvas.captureStream(30).getVideoTracks();
  track!.contentHint = "detail"; // each picture whole, as from the encoder of a phone: never a smaller one

  let now: { id: number; pc: RTCPeerConnection; alive?: ReturnType<typeof setInterval> } | undefined;
  const end = (id: number, tell = true) => {
    if (now?.id !== id) return;
    clearInterval(now.alive);
    now.pc.close();
    now = undefined;
    if (tell) say({ t: "way", try: id, way: "relay" });
  };
  const field = (sdp: string, name: string) => new RegExp(`a=${name}(\\S+)`).exec(sdp)![1]!;

  (globalThis as unknown as InPage).device = {
    end,
    show(bar, wide) {
      color = bar;
      // A new size empties it, and the stream must have no such picture.
      if (wide !== canvas.width > canvas.height) Object.assign(canvas, { width: canvas.height, height: canvas.width });
      draw();
    },
    async begin(id) {
      if (now) end(now.id, false);
      const pc = new RTCPeerConnection({ bundlePolicy: "max-bundle" });
      now = { id, pc };
      const t = pc.addTransceiver(track!, { direction: "sendonly" });
      const base = (c: RTCRtpCodec) => /packetization-mode=1.*42e01f/.test(c.sdpFmtpLine ?? "");
      t.setCodecPreferences(RTCRtpReceiver.getCapabilities("video")!.codecs.filter(base));
      const hands = pc.createDataChannel("hands", { negotiated: true, id: 0, ordered: false, maxRetransmits: 0 });
      let heard = 0;
      hands.onopen = () => {
        heard = performance.now();
        let n = 0;
        now!.alive = setInterval(() => {
          if (performance.now() - heard > 1200) return end(id);
          if (hands.readyState === "open") hands.send(JSON.stringify({ t: "alive", n: ++n }));
        }, 200);
      };
      hands.onmessage = ({ data }: MessageEvent<string>) => {
        heard = performance.now();
        const m = JSON.parse(data) as { t: string };
        if (m.t !== "alive") did(m);
      };
      // The numbers of the contract instead of the ones of this browser.
      const { sdp } = await pc.createOffer();
      const kind = field(sdp!, "rtpmap:");
      const lines = sdp!.split("\r\n").flatMap((l) => {
        if (l.startsWith("a=extmap")) return [];
        if (l.startsWith("m=video")) return ["m=video 9 UDP/TLS/RTP/SAVPF 102"];
        if (l === "a=mid:0") {
          return [
            l,
            "a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01",
            "a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/playout-delay",
          ];
        }
        return [l.replace(new RegExp(`^a=(rtpmap|rtcp-fb|fmtp):${kind} `), "a=$1:102 ")];
      });
      const places: object[] = [];
      let offered = false;
      pc.onicecandidate = ({ candidate }) => {
        if (candidate?.protocol !== "udp" || !candidate.address) return;
        const m = { t: "candidate", try: id, ip: candidate.address, port: candidate.port };
        if (offered) say(m);
        else places.push(m);
      };
      await pc.setLocalDescription({ type: "offer", sdp: lines.join("\r\n") });
      const own = pc.localDescription!.sdp;
      say({ t: "offer", try: id, ufrag: field(own, "ice-ufrag:"), pwd: field(own, "ice-pwd:"), fingerprint: field(own, "fingerprint:sha-256 ") });
      offered = true;
      places.forEach(say);
    },
    async answer({ ufrag, pwd, fingerprint }) {
      const made = { "ice-ufrag:": ufrag, "ice-pwd:": pwd, "fingerprint:sha-256 ": fingerprint };
      const lines = answer.map((l) => Object.entries(made).reduce((s, [name, v]) => (s.startsWith(`a=${name}`) ? `a=${name}${v}` : s), l));
      await now?.pc.setRemoteDescription({ type: "answer", sdp: `${lines.join("\r\n")}\r\n` });
    },
    async place(candidate) {
      await now?.pc.addIceCandidate({ candidate, sdpMid: "0", sdpMLineIndex: 0 });
    },
  };
}

export class OtherSide {
  /** What the visitor has said through the relay, and what came over the direct way. */
  readonly relayed: ToServer[] = [];
  readonly directly: Does[] = [];
  /** So many pictures went through the relay. */
  pictures = 0;
  /** The relay says to each who comes that there may be a direct way. */
  ways = true;
  /** The device's own addresses. A test can give others, which lead nowhere. */
  places: (c: Candidate) => Candidate = (c) => c;

  private socket?: WebSocketRoute;
  private jpeg = false;
  private tapped = false;
  private wide = false;
  /** The last try, and what was done in it. */
  private now = 0;
  private done = new Set<number>();
  private film?: ReturnType<typeof setInterval>;

  private constructor(
    private readonly server: BrowserServer,
    private readonly browser: Browser,
    private readonly page: Page,
  ) {}

  static async start(): Promise<OtherSide> {
    // Else its addresses are names, which only machines of the same net can read.
    const server = await chromium.launchServer({ channel: "chromium", args: ["--disable-features=WebRtcHideLocalIpsWithMdns"] });
    const browser = await chromium.connect(server.wsEndpoint());
    const page = await browser.newPage();
    const side = new OtherSide(server, browser, page);
    page.on("pageerror", (e) => console.log(`the device: ${e.message}`));
    await page.exposeFunction("say", (m: FromServer) => side.says(m));
    await page.exposeFunction("did", (m: Does) => {
      side.directly.push(m);
      side.does(m);
    });
    await page.evaluate(makeDevice, { answer: contract.sdp.answer.sdp, bar: BARS.direct[0] });
    return side;
  }

  /** The machine is gone from one moment to the next. */
  async kill(): Promise<void> {
    await this.server.kill();
  }

  async stop(): Promise<void> {
    clearInterval(this.film);
    await this.browser.close().catch(() => {});
    await this.server.close().catch(() => {});
  }

  /** The visitor's connection to the relay breaks. */
  cut(): void {
    const { socket } = this;
    this.gone();
    void socket?.close({ code: 1012 });
  }

  /** The operator switches the direct way on or off. */
  allow(on: boolean): void {
    this.ways = on;
    this.tell(on ? { t: "ways", direct: true, stun: [] } : { t: "ways", direct: false });
    if (!on) this.ask("end", this.now, false);
  }

  /** The device gives the direct way up. */
  breaks(): void {
    this.ask("end", this.now);
  }

  private tell(m: FromServer): void {
    this.socket?.send(JSON.stringify(m));
  }

  /** The visitor connects to the relay. */
  meet(socket: WebSocketRoute): void {
    this.gone();
    this.socket = socket;
    socket.onMessage((raw) => {
      const m = JSON.parse(String(raw)) as ToServer;
      if (m.t === "line") return this.socket === socket ? this.tell(m) : undefined;
      this.relayed.push(m);
      if (this.socket === socket) this.hears(m);
    });
    socket.onClose(() => {
      if (this.socket === socket) this.gone();
      void socket.close();
    });
  }

  private gone(): void {
    this.socket = undefined;
    this.rest();
    this.ask("end", this.now, false);
  }

  private rest(): void {
    clearInterval(this.film);
    this.film = undefined;
  }

  private hears(m: ToServer): void {
    switch (m.t) {
      case "view":
        this.tell({ t: "demo", state: "running", app: "Shop", waited_seconds: 5 });
        this.play();
        this.tell({ t: "state", state: "running" });
        if (this.ways) this.allow(true);
        return;
      case "codec":
        this.jpeg = m.want === "jpeg";
        return this.play();
      case "direct":
        this.done.clear();
        this.now = m.try;
        return this.ask("begin", m.try);
      case "answer":
        // The direct way needs H.264, and it is made once for both.
        if (this.jpeg) this.play("h264");
        return this.ask("answer", m);
      case "way":
        if (m.way === "direct") return this.rest();
        this.ask("end", m.try, false);
        return this.play();
      case "touch":
      case "rotate":
        return this.does(m);
      case "candidate":
        return this.ask("place", `candidate:1 1 udp 1677729535 ${m.ip} ${m.port} typ srflx raddr 0.0.0.0 rport 0`);
    }
  }

  /** From the device to the visitor. */
  private says(m: FromServer): void {
    if (m.t === "candidate") m = this.places(m);
    this.tell(m);
    if (m.t === "way") this.play();
  }

  /** Each thing once, whichever way it came first. */
  private does(m: Does): void {
    if (m.n !== undefined) {
      if (this.done.has(m.n)) return;
      this.done.add(m.n);
    }
    if (m.t === "touch" && m.phase === "up") this.tapped = true;
    else if (m.t === "rotate") this.wide = m.to === "landscape";
    else return;
    this.ask("show", BARS.direct[this.tapped ? 1 : 0], this.wide);
    if (this.film) this.play();
    else this.greet("h264");
  }

  private ask<K extends keyof Device>(what: K, ...args: Parameters<Device[K]>): void {
    const call = (all: unknown[]) => {
      const [name, ...given] = all as [keyof Device, never, never];
      return (globalThis as unknown as InPage).device[name](...given);
    };
    // It may be gone: that is what some tests are about.
    void this.page.evaluate(call, [what, ...args]).catch((e: Error) => {
      if (this.browser.isConnected()) console.log(`the device, ${what}: ${e.message}`);
    });
  }

  private greet(codec: "h264" | "jpeg"): Part {
    const name = this.wide ? "wide" : this.tapped ? "tapped" : "start";
    const part = parts.find((p) => p.name === name && (p.codec === "jpeg") === (codec === "jpeg"))!;
    this.tell({ t: "hello", width: part.width, height: part.height, codec: part.codec, device: "iPhone 17" } satisfies Hello);
    return part;
  }

  /** The relay's pictures, from a key frame on. */
  private play(codec: "h264" | "jpeg" = this.jpeg ? "jpeg" : "h264"): void {
    this.rest();
    const part = this.greet(codec);
    let i = 0;
    const next = () => {
      const data = part.frames[i % part.frames.length]!;
      const head = Buffer.alloc(16);
      head[0] = codec === "jpeg" ? 2 : 1;
      head[1] = codec === "jpeg" || i % part.frames.length === 0 ? 1 : 0;
      head.writeUInt32BE(this.pictures++, 4);
      head.writeBigUInt64BE(BigInt(Math.round(performance.now() * 1000)), 8);
      this.socket?.send(Buffer.concat([head, data]));
      i++;
    };
    next();
    this.film = setInterval(next, codec === "jpeg" ? 200 : 33);
  }
}
