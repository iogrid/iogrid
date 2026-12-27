import type { Edges } from "./edges";
import type { Hello, Picture, ToServer } from "./protocol";
import type { Route } from "./ways";

/** So many pictures may wait for the decoder. More = this browser is too slow for them. */
const WAITING = 8;
const BROKEN = 3;
const BROKEN_WITHIN = 30_000;

/** What the device may send, in kbit/s, from the best down. It begins with the first. */
const RATES = [3000, 1500, 800, 400];
const DOWN_AFTER = 3_000;
const UP_AFTER = 20_000;

/**
 * Asks for smaller pictures when this browser is too slow for them, or when some are missing: demo-gateway leaves out what a slow line
 * cannot take, and that is seen in their numbers. One that paces does that itself, and long before one is missing.
 */
export class Rate {
  paced = false;
  private step = 0;
  private last = -1;
  private changed = 0;

  constructor(private readonly ask: (kbps: number) => void) {}

  /** The connection is a new one. */
  again(): void {
    this.last = -1;
  }

  picture(n: number, now: number, tooSlow = false): void {
    const missing = !this.paced && this.last >= 0 && n !== (this.last + 1) % 2 ** 32;
    this.last = n;
    const since = now - this.changed;
    if (missing || tooSlow) {
      if (this.step === RATES.length - 1) this.changed = now;
      else if (since > DOWN_AFTER || this.step === 0) this.to(this.step + 1, now);
    } else if (this.step > 0 && since > UP_AFTER) {
      this.to(this.step - 1, now);
    }
  }

  private to(step: number, now: number): void {
    this.step = step;
    this.changed = now;
    this.ask(RATES[step]!);
  }
}

/**
 * The glass of the phone. The pictures of the relay are drawn on the canvas: H.264 with
 * WebCodecs, or JPEG where the browser has no WebCodecs. Of several that are ready only the
 * newest one is drawn. Those that come directly are in the video, which lies on the canvas.
 * The canvas stays under it: it has the size, the focus and the fingers.
 */
export class Screen {
  private readonly rate = new Rate((kbps) => this.ask({ t: "quality", kbps }));
  private hello?: Hello;
  private route: Route = "relay";
  private decoder?: VideoDecoder;
  private early: Picture[] | null = null; // while the browser says whether it can
  private needKey = true;
  /** Nothing is made ready for the pictures of the relay: the next one has to do that. */
  private asleep = false;
  private broken: number[] = [];
  private next?: VideoFrame | ImageBitmap;
  private frame = 0;
  private jpeg?: Picture; // the newest that waits
  private reading = false;
  private closed = false;
  private turn = 0; // goes up with each reset

  constructor(
    private readonly canvas: HTMLCanvasElement,
    private readonly video: HTMLVideoElement,
    private readonly ask: (m: ToServer) => void,
    /** A picture is there. The browser draws only in a tab that is seen, so this does not wait for that. */
    private readonly ready: () => void,
    /** What lies around the glass, where it fills a screen of another shape. */
    private readonly edges?: Edges,
  ) {
    // The phone was turned: the frame around the canvas turns with it.
    video.addEventListener("resize", this.fit);
  }

  /** The next pictures are of this kind. */
  begin(hello: Hello): void {
    this.hello = hello;
    this.rate.again();
    this.reset();
    this.asleep = this.route === "direct";
    if (hello.codec !== "jpeg" && !this.asleep) void this.prepare(hello);
  }

  /** The relay sees itself how much the line to this page carries. */
  paced(yes: boolean): void {
    this.rate.paced = yes;
  }

  /** The pictures go another way from now on. Nobody must see that: one of them is always there. */
  use(route: Route): void {
    const { route: before, video } = this;
    this.route = route;
    video.style.opacity = route === "direct" ? "1" : "";
    if (route === "direct") {
      this.fit();
      this.reset(); // a phone has few decoders
      this.asleep = true;
      this.direct();
    } else if (before === "direct") {
      // What he saw last stays until the relay has brought something newer.
      this.draw(video, this.canvas.width, this.canvas.height);
    }
  }

  close(): void {
    this.closed = true;
    this.reset();
    cancelAnimationFrame(this.frame);
    this.video.removeEventListener("resize", this.fit);
  }

  picture(p: Picture): void {
    const hello = this.hello;
    if (!hello || this.closed || p.jpeg !== (hello.codec === "jpeg")) return;
    if (this.asleep) {
      if (this.route !== "relay") return;
      this.begin(hello);
    }
    if (p.jpeg) {
      this.rate.picture(p.number, performance.now());
      this.jpeg = p;
      void this.readJpeg();
      return;
    }
    if (this.early) {
      if (p.key) this.early = [p];
      else if (this.early.length > 0) this.early.push(p);
      return;
    }
    if (!this.decoder) return;
    if (p.key) this.needKey = false;
    if (this.needKey) return; // it has asked for one
    const slow = !p.key && this.decoder.decodeQueueSize > WAITING;
    this.rate.picture(p.number, performance.now(), slow);
    if (slow) {
      this.needKey = true;
      this.ask({ t: "keyframe" });
      return;
    }
    try {
      this.decoder.decode(new EncodedVideoChunk({ type: p.key ? "key" : "delta", timestamp: p.time, data: p.data }));
    } catch {
      this.fails(hello); // it does not even take it
    }
  }

  /**
   * The canvas turns with the video. It keeps its size: a video may have fewer pixels than the
   * glass, and the phone must not shrink for that. A new size empties it, so only under the video.
   */
  private readonly fit = () => {
    const { route, canvas, video } = this;
    if (route === "direct" && video.videoWidth > video.videoHeight !== canvas.width > canvas.height) this.size(canvas.height, canvas.width);
  };

  /** The browser says when the video has a new picture. */
  private readonly direct = () => {
    const { edges, video } = this;
    if (!edges || this.closed || this.route !== "direct") return;
    edges.changed(video);
    video.requestVideoFrameCallback?.(this.direct);
  };

  private size(width: number, height: number): void {
    const { canvas } = this;
    if (canvas.width === width && canvas.height === height) return;
    canvas.width = width;
    canvas.height = height;
    this.edges?.shape(width, height);
  }

  private draw(from: CanvasImageSource, width: number, height: number): void {
    this.size(width, height);
    this.canvas.getContext("2d")?.drawImage(from, 0, 0, width, height);
    this.edges?.changed(this.canvas);
  }

  private reset(): void {
    this.turn++;
    if (this.decoder && this.decoder.state !== "closed") this.decoder.close();
    this.decoder = undefined;
    this.early = null;
    this.needKey = true;
    this.jpeg = undefined;
    this.next?.close();
    this.next = undefined;
  }

  private async prepare(hello: Hello): Promise<void> {
    const { turn } = this;
    this.early = [];
    // No description: the parameter sets are in front of each key frame (Annex B).
    const config: VideoDecoderConfig = { codec: hello.codec, optimizeForLatency: true };
    const can =
      typeof VideoDecoder !== "undefined" &&
      (await VideoDecoder.isConfigSupported(config).then((a) => a.supported, () => false));
    if (this.turn !== turn) return;
    const early = this.early ?? [];
    this.early = null;
    if (!can) {
      this.wantJpeg();
      return;
    }
    const decoder = new VideoDecoder({
      output: (f) => (this.decoder === decoder ? this.show(f) : f.close()),
      error: () => {
        if (this.decoder === decoder) this.fails(hello);
      },
    });
    this.decoder = decoder;
    decoder.configure(config);
    early.forEach((p) => this.picture(p));
  }

  /** While a direct way is tried the device makes H.264 for it, and JPEG again after it. The last picture stays. */
  private wantJpeg(): void {
    if (this.route === "relay") this.ask({ t: "codec", want: "jpeg" });
    else this.asleep = true;
  }

  /** A broken picture: begin anew. Too many of them: this browser is better off with JPEG. */
  private fails(hello: Hello): void {
    const now = performance.now();
    this.broken = [...this.broken.filter((t) => now - t < BROKEN_WITHIN), now];
    this.reset();
    if (this.broken.length >= BROKEN) {
      this.wantJpeg();
      return;
    }
    void this.prepare(hello).then(() => this.ask({ t: "keyframe" }));
  }

  private async readJpeg(): Promise<void> {
    if (this.reading) return;
    this.reading = true;
    for (let p = this.jpeg; p && !this.closed; p = this.jpeg) {
      this.jpeg = undefined;
      const hello = this.hello;
      // A copy: the bytes of a message may not be the ones of a Blob in every type library.
      const bitmap = await createImageBitmap(new Blob([p.data.slice()], { type: "image/jpeg" })).catch(() => null);
      if (!bitmap) continue;
      if (this.closed || this.hello !== hello) bitmap.close();
      else this.show(bitmap);
    }
    this.reading = false;
  }

  private show(f: VideoFrame | ImageBitmap): void {
    this.next?.close();
    this.next = f;
    this.ready();
    if (this.frame) return;
    this.frame = requestAnimationFrame(() => {
      this.frame = 0;
      const { next, hello } = this;
      this.next = undefined;
      if (!next || !hello) return;
      this.draw(next, hello.width, hello.height);
      next.close();
    });
  }
}
