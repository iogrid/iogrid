import type { Hello, Picture, ToServer } from "./protocol";

/** So many pictures may wait for the decoder. More = this browser is too slow for them. */
const WAITING = 8;
const BROKEN = 3;
const BROKEN_WITHIN = 30_000;

/** What the device may send, in kbit/s, from the best down. It begins with the first. */
const RATES = [3000, 1500, 800, 400];
const DOWN_AFTER = 3_000;
const UP_AFTER = 20_000;

/**
 * Asks for smaller pictures when some are missing: demo-gateway leaves out what a slow line
 * cannot take, and that is seen in their numbers.
 */
export class Rate {
  private step = 0;
  private last = -1;
  private changed = 0;

  constructor(private readonly ask: (kbps: number) => void) {}

  /** The connection is a new one. */
  again(): void {
    this.last = -1;
  }

  picture(n: number, now: number, tooSlow = false): void {
    const missing = this.last >= 0 && n !== (this.last + 1) % 2 ** 32;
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
 * Draws the pictures of the device: H.264 with WebCodecs, or JPEG where the browser has no
 * WebCodecs. Of several that are ready only the newest one is drawn.
 */
export class Screen {
  private readonly rate = new Rate((kbps) => this.ask({ t: "quality", kbps }));
  private hello?: Hello;
  private decoder?: VideoDecoder;
  private early: Picture[] | null = null; // while the browser says whether it can
  private needKey = true;
  private broken: number[] = [];
  private next?: VideoFrame | ImageBitmap;
  private frame = 0;
  private jpeg?: Picture; // the newest that waits
  private reading = false;
  private closed = false;

  constructor(
    private readonly canvas: HTMLCanvasElement,
    private readonly ask: (m: ToServer) => void,
    /** A picture is there. The browser draws only in a tab that is seen, so this does not wait for that. */
    private readonly ready: () => void,
  ) {}

  /** The next pictures are of this kind. */
  begin(hello: Hello): void {
    this.hello = hello;
    this.rate.again();
    this.reset();
    if (hello.codec !== "jpeg") void this.prepare(hello);
  }

  close(): void {
    this.closed = true;
    this.reset();
    cancelAnimationFrame(this.frame);
  }

  picture(p: Picture): void {
    const hello = this.hello;
    if (!hello || this.closed || p.jpeg !== (hello.codec === "jpeg")) return;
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

  private reset(): void {
    if (this.decoder && this.decoder.state !== "closed") this.decoder.close();
    this.decoder = undefined;
    this.early = null;
    this.needKey = true;
    this.jpeg = undefined;
    this.next?.close();
    this.next = undefined;
  }

  private async prepare(hello: Hello): Promise<void> {
    this.early = [];
    // No description: the parameter sets are in front of each key frame (Annex B).
    const config: VideoDecoderConfig = { codec: hello.codec, optimizeForLatency: true };
    const can =
      typeof VideoDecoder !== "undefined" &&
      (await VideoDecoder.isConfigSupported(config).then((a) => a.supported, () => false));
    if (this.hello !== hello || this.closed) return;
    const early = this.early ?? [];
    this.early = null;
    if (!can) {
      this.ask({ t: "codec", want: "jpeg" });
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

  /** A broken picture: begin anew. Too many of them: this browser is better off with JPEG. */
  private fails(hello: Hello): void {
    const now = performance.now();
    this.broken = [...this.broken.filter((t) => now - t < BROKEN_WITHIN), now];
    this.reset();
    if (this.broken.length >= BROKEN) {
      this.ask({ t: "codec", want: "jpeg" });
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
      const { next, hello, canvas } = this;
      this.next = undefined;
      if (!next || !hello) return;
      if (canvas.width !== hello.width || canvas.height !== hello.height) {
        canvas.width = hello.width;
        canvas.height = hello.height;
      }
      canvas.getContext("2d")?.drawImage(next, 0, 0, hello.width, hello.height);
      next.close();
    });
  }
}
