import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Connection, type Handlers } from "@/lib/demo/connection";
import type { Hello, Picture, ToServer } from "@/lib/demo/protocol";
import { Rate, Screen } from "@/lib/demo/screen";

class Socket {
  static all: Socket[] = [];
  static readonly OPEN = 1;
  readyState = 1;
  bufferedAmount = 0;
  sent: string[] = [];
  closed = 0;
  onopen?: () => void;
  onmessage?: (e: { data: unknown }) => void;
  onclose?: (e: { code: number }) => void;
  constructor(readonly url: string, readonly protocol: string) {
    Socket.all.push(this);
  }
  send(m: string) {
    this.sent.push(m);
  }
  close(code: number) {
    this.closed = code;
  }
}
const last = () => Socket.all.at(-1)!;

describe("the connection of a visitor", () => {
  let on: { [K in keyof Handlers]: ReturnType<typeof vi.fn> };
  let c: Connection;
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", Socket);
    Socket.all = [];
    on = { message: vi.fn(), picture: vi.fn(), anew: vi.fn(), link: vi.fn(), closed: vi.fn() };
    c = new Connection("wss://build.example/v1/demos/d1/view", "the-key", on as unknown as Handlers);
    c.start();
  });
  afterEach(() => {
    c.stop();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
  const state = { data: '{"t":"demo","state":"running","app":"Shop","waited_seconds":1}' };

  it("shows the key in the first message, and nowhere else", () => {
    last().onopen!();
    expect(last().sent[0]).toBe('{"t":"view","key":"the-key"}');
    expect(last().sent.join().split("the-key")).toHaveLength(2);
    expect(last().url + last().protocol).not.toContain("the-key");
  });

  it("says the time zone of the visitor behind the key, with each connection, and nothing when the browser has none", () => {
    const format = vi.spyOn(Intl, "DateTimeFormat");
    const is = (timeZone?: string) => format.mockReturnValue({ resolvedOptions: () => ({ timeZone }) } as unknown as Intl.DateTimeFormat);
    const opens = () => {
      last().onopen!();
      return last().sent.slice(1);
    };
    is("Asia/Muscat");
    expect(opens()).toEqual(['{"t":"zone","name":"Asia/Muscat"}']);
    for (const [zone, said] of [["Asia/Tokyo", ['{"t":"zone","name":"Asia/Tokyo"}']], [undefined, []]] as const) {
      is(zone);
      last().onclose!({ code: 1006 });
      vi.advanceTimersByTime(10_000);
      expect(opens()).toEqual(said);
    }
    format.mockRestore();
  });

  it("says nothing on a line that is closing: no question, and nothing that he does", () => {
    last().onopen!();
    last().onmessage!(state);
    const said = [...last().sent];
    last().readyState = 2; // the relay has said goodbye, and the page has not heard of it yet
    c.send({ t: "touch", phase: "down", x: 1, y: 2, id: 0 });
    c.send({ t: "end" });
    c.doubt();
    vi.advanceTimersByTime(300);
    expect(last().sent).toEqual(said);
    expect(Socket.all).toHaveLength(1);
  });

  it("connects again, slower each time, and at once when the network is back", () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    for (const [i, wait] of [500, 1000, 2000, 4000, 8000, 8000].entries()) {
      last().onclose!({ code: 1006 });
      expect(on.link).toHaveBeenLastCalledWith("lost", i + 1);
      vi.advanceTimersByTime(wait - 1);
      expect(Socket.all).toHaveLength(i + 1);
      vi.advanceTimersByTime(1);
      expect(Socket.all).toHaveLength(i + 2);
    }
    last().onclose!({ code: 1012 });
    window.dispatchEvent(new Event("online"));
    window.dispatchEvent(new Event("online"));
    expect(Socket.all).toHaveLength(8);
    last().onmessage!(state);
    expect(on.link).toHaveBeenLastCalledWith("open", 0);
    last().onclose!({ code: 1006 });
    expect(on.link).toHaveBeenLastCalledWith("lost", 1);
  });

  it("a phone that wakes up connects anew, because nobody has told it that the line is dead", () => {
    const visible = (now: boolean) => {
      vi.spyOn(document, "visibilityState", "get").mockReturnValue(now ? "visible" : "hidden");
      document.dispatchEvent(new Event("visibilitychange"));
    };
    last().onopen!();
    last().onmessage!(state);
    // A short look at something else changes nothing.
    visible(false);
    vi.advanceTimersByTime(20_000);
    visible(true);
    expect(Socket.all).toHaveLength(1);
    visible(false);
    window.dispatchEvent(new Event("online")); // while nobody looks
    vi.advanceTimersByTime(20_001);
    visible(true);
    expect(Socket.all).toHaveLength(2);
    expect(Socket.all[0]!.closed).toBe(1000);
    // The old one has nothing to say any more.
    on.link.mockClear();
    Socket.all[0]!.onclose!({ code: 4409 });
    expect([on.closed.mock.calls, on.link.mock.calls]).toEqual([[], []]);
    last().onmessage!(state);
    expect(on.link).toHaveBeenLastCalledWith("open", 0);
    vi.restoreAllMocks();
  });

  it("says when what the last connection had said does not hold any more", () => {
    expect(on.anew).toHaveBeenCalledOnce(); // it begins
    last().onclose!({ code: 1006 });
    expect(on.anew).toHaveBeenCalledTimes(2);
    window.dispatchEvent(new Event("online"));
    expect([Socket.all.length, on.anew.mock.calls.length]).toEqual([2, 3]);
  });

  it("a connection that does not open is given up", () => {
    vi.spyOn(Math, "random").mockReturnValue(1);
    vi.advanceTimersByTime(9_999);
    expect(on.link).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(on.link).toHaveBeenLastCalledWith("lost", 1);
    last().onclose!({ code: 1006 }); // the browser says it later
    expect(on.link).toHaveBeenCalledOnce();
    vi.advanceTimersByTime(500);
    expect(Socket.all).toHaveLength(2);
    last().onopen!();
    vi.advanceTimersByTime(60_000);
    expect(on.link).toHaveBeenCalledOnce();
  });

  describe("a line that breaks without a word", () => {
    const line = { data: '{"t":"line"}' };
    const picture = { data: new ArrayBuffer(3) };
    const asked = () => last().sent.filter((m) => m === line.data).length;
    const states = () => on.link.mock.calls.map(([is]) => is as string);
    const seen = (now: boolean) => vi.spyOn(document, "visibilityState", "get").mockReturnValue(now ? "visible" : "hidden");
    beforeEach(() => {
      seen(true);
      vi.spyOn(Math, "random").mockReturnValue(1);
      last().onopen!();
    });
    afterEach(() => void vi.restoreAllMocks());

    it("asks from the first word on, and gives on what the relay says about its line", () => {
      vi.advanceTimersByTime(6_000);
      expect(asked(), "nobody has let it in yet").toBe(0);
      last().onmessage!(state);
      on.message.mockClear();
      for (let i = 0; i < 40; i++) {
        vi.advanceTimersByTime(1_500);
        last().onmessage!({ data: '{"t":"line","paces":true}' });
      }
      expect([asked(), states(), Socket.all.length]).toEqual([40, ["open"], 1]);
      expect(on.message.mock.calls).toEqual(Array(40).fill([{ t: "line", paces: true }]));
    });

    it("while pictures come it asks every five seconds, to know how long an answer takes", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      for (let i = 0; i < 100; i++) {
        vi.advanceTimersByTime(200);
        last().onmessage!({ data: new ArrayBuffer(3) });
        if (i % 25 === 0) last().onmessage!(line);
      }
      expect([asked(), Socket.all.length]).toEqual([5, 1]);
    });

    it("opens a second one beside it after 0.7 s of silence, and the first that speaks goes on", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      last().onmessage!(picture);
      vi.advanceTimersByTime(699);
      expect(Socket.all).toHaveLength(1);
      vi.advanceTimersByTime(1);
      const [first, second] = Socket.all as [Socket, Socket];
      expect([Socket.all.length, first.closed, second.sent]).toEqual([2, 0, []]);
      first.onmessage!(line); // it was only slow
      expect([second.closed, second.onopen, states()]).toEqual([undefined, null, ["open"]]);

      vi.advanceTimersByTime(1_800); // it is known to be slow now
      expect(Socket.all).toHaveLength(2);
      vi.advanceTimersByTime(100);
      expect(Socket.all).toHaveLength(3);
      on.anew.mockClear();
      last().onopen!();
      expect([first.closed, last().sent[0], on.anew.mock.calls.length]).toEqual([1000, '{"t":"view","key":"the-key"}', 1]);
      first.onmessage!(line); // too late
      first.onclose!({ code: 4409 });
      last().onmessage!(state);
      expect([states(), on.closed.mock.calls]).toEqual([["open", "open"], []]);
      c.send({ t: "end" });
      expect(last().sent.at(-1)).toBe('{"t":"end"}');
    });

    it("a slow line gets more time, and one that takes the second connection too", () => {
      last().onmessage!(state);
      vi.advanceTimersByTime(400);
      last().onmessage!(line); // so an answer takes 0.4 s, give or take 0.2
      last().onmessage!(picture);
      vi.advanceTimersByTime(300 + 1_599);
      expect(Socket.all).toHaveLength(1);
      vi.advanceTimersByTime(101);
      expect(Socket.all).toHaveLength(2);
      last().onopen!();
      last().onmessage!(state);
      last().onmessage!(line);
      last().onmessage!(picture);
      vi.advanceTimersByTime(300 + 1_600);
      expect(Socket.all.length, "it knows that of the first one").toBe(2);
      vi.advanceTimersByTime(200);
      expect(Socket.all).toHaveLength(3);
    });

    it("asks at once when somebody doubts, and does not open one after the other", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      last().onmessage!(picture);
      c.doubt();
      c.doubt();
      expect(asked()).toBe(2);
      vi.advanceTimersByTime(500);
      expect(Socket.all).toHaveLength(2);
      last().onclose!({ code: 1006 }); // there is no network
      vi.advanceTimersByTime(900);
      expect(Socket.all).toHaveLength(2);
      vi.advanceTimersByTime(100);
      expect(Socket.all).toHaveLength(3);
      c.stop();
      expect([last().closed, last().onopen]).toEqual([undefined, null]);
    });

    it("says it after three seconds, and begins anew after six when nothing comes", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      vi.advanceTimersByTime(2_900);
      expect(states()).toEqual(["open"]);
      vi.advanceTimersByTime(100);
      expect(states()).toEqual(["open", "quiet"]);
      vi.advanceTimersByTime(3_000);
      expect(states()).toEqual(["open", "quiet", "lost"]);
      vi.advanceTimersByTime(500);
      expect(Socket.all).toHaveLength(3);
    });

    it("is there again with the first word, also with a picture", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      vi.advanceTimersByTime(3_000);
      expect(states()).toEqual(["open", "quiet"]);
      Socket.all[0]!.onmessage!({ data: new ArrayBuffer(3) });
      expect(states()).toEqual(["open", "quiet", "open"]);
      vi.advanceTimersByTime(2_900);
      expect(states()).toHaveLength(3);
    });

    it("an older relay does not answer, and is there all the same", () => {
      last().onmessage!(state);
      vi.advanceTimersByTime(60_000);
      expect([states(), Socket.all.length]).toEqual([["open"], 1]);
    });

    it("says it as soon when the line breaks again before the first answer", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      last().onclose!({ code: 1006 });
      vi.advanceTimersByTime(500);
      last().onopen!();
      last().onmessage!(state);
      vi.advanceTimersByTime(3_000);
      expect(states()).toEqual(["open", "lost", "open", "quiet"]);
    });

    it("comes to rest at an older relay after one that answers", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      last().onclose!({ code: 1006 });
      for (const [i, wait] of [500, 1_700, 6_500].entries()) {
        vi.advanceTimersByTime(wait);
        expect(Socket.all).toHaveLength(i + 2);
        last().onopen!();
        last().onmessage!(state);
      }
      vi.advanceTimersByTime(60_000);
      expect([states().at(-1), Socket.all.length]).toEqual(["open", 4]);
    });

    it("comes to rest there also when it sends pictures", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      last().onmessage!(picture);
      for (let i = 0, n = 1; i < 1_200; i++) {
        vi.advanceTimersByTime(50);
        if (Socket.all.length > n) {
          last().onopen!();
          last().onmessage!(state);
          last().onmessage!(picture);
        }
        n = Socket.all.length;
      }
      expect(Socket.all.length).toBeLessThanOrEqual(3);
    });

    it("whoever comes back to the page is not told so for what was missed meanwhile", () => {
      last().onmessage!(state);
      last().onmessage!(line);
      vi.advanceTimersByTime(600);
      seen(false);
      vi.advanceTimersByTime(15_000);
      seen(true);
      vi.advanceTimersByTime(350);
      expect([states(), Socket.all.length, asked()]).toEqual([["open"], 1, 3]);
    });

    it("believes the browser at once when it has no network, and is back by itself", () => {
      last().onmessage!(state);
      window.dispatchEvent(new Event("offline"));
      expect(states()).toEqual(["open", "lost"]);
      last().onclose!({ code: 1006 }); // minutes later
      expect(states()).toHaveLength(2);
      window.dispatchEvent(new Event("online"));
      expect(Socket.all).toHaveLength(2);
      last().onmessage!(state);
      expect(states()).toEqual(["open", "lost", "open"]);
    });
  });

  it.each([[1000, "over"], [4401, "unknown"], [4409, "elsewhere"]])("after %i it stays closed: %s", (code, why) => {
    last().onclose!({ code });
    expect(on.closed).toHaveBeenCalledWith(why);
    window.dispatchEvent(new Event("online"));
    vi.runAllTimers();
    expect(Socket.all).toHaveLength(1);
  });

  it("leaves out fingers that move when the line is slow, and nothing else", () => {
    last().bufferedAmount = 1 << 20;
    for (const phase of ["down", "move", "up"] as const) c.send({ t: "touch", phase, x: 0, y: 0, id: 0 });
    expect(last().sent.map((m) => (JSON.parse(m) as { phase: string }).phase)).toEqual(["down", "up"]);
    last().readyState = 3;
    c.send({ t: "end" });
    expect(last().sent).toHaveLength(2);
  });

  describe("on a line that is only slow, or was not looked at", () => {
    /** The relay answers each question after so many milliseconds. */
    const answers = (s: Socket, after: () => number) => {
      s.send = (m) => {
        s.sent.push(m);
        if (m === '{"t":"line"}') setTimeout(() => s.onmessage?.({ data: '{"t":"line","paces":true}' }), after());
      };
    };

    // An iPhone stops the timers of a page behind another app. The time goes on, and nothing runs.
    it.each([2_000, 5_000, 8_000, 19_000])("goes on where it was after %i ms behind another app", (away) => {
      const s = last();
      const seen = vi.spyOn(document, "visibilityState", "get");
      const visible = (now: boolean) => {
        seen.mockReturnValue(now ? "visible" : "hidden");
        document.dispatchEvent(new Event("visibilitychange"));
      };
      answers(s, () => 100);
      s.onopen!();
      s.onmessage!(state);
      vi.advanceTimersByTime(1_000);
      on.link.mockClear();
      visible(false);
      vi.setSystemTime(Date.now() + away);
      visible(true);
      vi.advanceTimersByTime(3_000);
      expect([Socket.all.length, on.link.mock.calls]).toEqual([1, []]);
      seen.mockRestore();
    });

    // Each new connection begins with a whole picture, and that of a tablet takes more than a second on a line that loses some.
    it.each([[1_500, 1], [2_500, 2]])("waits %i ms for the first picture, over %i connections, and does not begin again and again", (picture, connections) => {
      const begins = (s: Socket) => {
        let before = true; // the first answer overtakes the picture
        answers(s, () => {
          const after = before ? 100 : picture;
          before = false;
          return after;
        });
        s.onopen!();
        s.onmessage!(state);
      };
      begins(last());
      for (let i = 0, n = 1; i < 200; i++) {
        vi.advanceTimersByTime(50);
        if (Socket.all.length > n) begins(last());
        n = Socket.all.length;
      }
      expect(Socket.all).toHaveLength(connections);
    });

    it("leaves nothing that he has typed behind in the first connection, and goes on over a second one for a finger", () => {
      const s = last();
      let slow = 100;
      answers(s, () => slow);
      s.onopen!();
      s.onmessage!(state);
      vi.advanceTimersByTime(2_000);
      slow = 2_500;
      c.send({ t: "text", text: "a" });
      vi.advanceTimersByTime(2_400);
      expect(Socket.all).toHaveLength(1);
      slow = 100;
      vi.advanceTimersByTime(2_000);
      expect(Socket.all).toHaveLength(1);
      slow = 60_000;
      c.send({ t: "touch", phase: "down", x: 0, y: 0, id: 0 });
      vi.advanceTimersByTime(4_500);
      expect(Socket.all).toHaveLength(2);
    });
  });

  it("drops messages that nobody can read", () => {
    for (const data of ["", "{}", '{"t":"x"}', new ArrayBuffer(3)]) last().onmessage!({ data });
    expect(on.message).not.toHaveBeenCalled();
    expect(on.picture).not.toHaveBeenCalled();
  });
});

describe("the screen", () => {
  const h264: Hello = { t: "hello", width: 402, height: 874, codec: "avc1.42001f", device: "x" };
  let decoders: { queue: string[]; decodeQueueSize: number; state: string; output(f: object): void; error(): void }[];
  let supported: boolean;
  let asked: ToServer[];
  let screen: Screen;
  let video: HTMLVideoElement;
  let ready: number;
  const picture = (number: number, key = false, jpeg = false): Picture => ({ jpeg, key: key || jpeg, number, time: number, data: new Uint8Array(3) });
  const settle = () => new Promise((r) => setTimeout(r, 0));

  beforeEach(() => {
    decoders = [];
    asked = [];
    ready = 0;
    video = document.createElement("video");
    supported = true;
    vi.stubGlobal("EncodedVideoChunk", class {
      constructor(readonly o: { type: string; timestamp: number }) {}
    });
    vi.stubGlobal("VideoDecoder", class {
      static isConfigSupported = async () => ({ supported });
      queue: string[] = [];
      decodeQueueSize = 0;
      state = "configured";
      output: (f: object) => void;
      error: () => void;
      constructor(o: { output(f: object): void; error(): void }) {
        this.output = o.output;
        this.error = o.error;
        decoders.push(this);
      }
      configure() {}
      close() {
        this.state = "closed";
      }
      decode(c: { o: { type: string; timestamp: number } }) {
        this.queue.push(`${c.o.type} ${c.o.timestamp}`);
      }
    });
    screen = new Screen(document.createElement("canvas"), video, (m) => asked.push(m), () => ready++);
  });
  afterEach(() => {
    screen.close();
    vi.unstubAllGlobals();
  });

  it("begins with a key frame, also with pictures that came too early", async () => {
    screen.picture(picture(1, true)); // before the hello
    screen.begin(h264);
    [picture(2), picture(3, true), picture(4)].forEach((p) => screen.picture(p));
    await settle();
    [picture(5), picture(6, false, true)].forEach((p) => screen.picture(p));
    expect(decoders[0]!.queue).toEqual(["key 3", "delta 4", "delta 5"]);
    // After a turn the next picture is a key frame again.
    screen.begin({ ...h264, width: 874, height: 402 });
    await settle();
    [picture(7), picture(8, true)].forEach((p) => screen.picture(p));
    expect(decoders[1]!.queue).toEqual(["key 8"]);
    expect(decoders[0]!.state).toBe("closed");
  });

  it("asks for JPEG when the browser cannot show H.264, or has no WebCodecs", async () => {
    supported = false;
    screen.begin(h264);
    await settle();
    vi.stubGlobal("VideoDecoder", undefined);
    screen.begin(h264);
    await settle();
    expect(asked).toEqual([{ t: "codec", want: "jpeg" }, { t: "codec", want: "jpeg" }]);
  });

  it("begins anew after a broken picture, and takes JPEG after the third one", async () => {
    screen.begin(h264);
    await settle();
    for (let i = 0; i < 3; i++) {
      decoders.at(-1)!.error();
      await settle();
    }
    expect(decoders).toHaveLength(3);
    expect(asked).toEqual([{ t: "keyframe" }, { t: "keyframe" }, { t: "codec", want: "jpeg" }]);
  });

  it("a picture that the decoder does not even take is a broken one", async () => {
    screen.begin(h264);
    await settle();
    screen.picture(picture(1, true));
    vi.stubGlobal("EncodedVideoChunk", class {
      constructor() {
        throw new TypeError("not a time");
      }
    });
    screen.picture(picture(2));
    await settle();
    expect(decoders).toHaveLength(2);
    expect(asked).toEqual([{ t: "keyframe" }]);
  });

  describe("beside a direct way", () => {
    const drawn: { from: object; size: string }[] = [];
    let canvas: HTMLCanvasElement;
    let sizes: { videoWidth: number; videoHeight: number };
    beforeEach(() => {
      drawn.length = 0;
      canvas = document.createElement("canvas");
      Object.assign(canvas, { getContext: () => ({ drawImage: (from: object, _x: number, _y: number, w: number, h: number) => drawn.push({ from, size: `${w}x${h}` }) }) });
      sizes = { videoWidth: 402, videoHeight: 874 };
      for (const k of ["videoWidth", "videoHeight"] as const) Object.defineProperty(video, k, { get: () => sizes[k] });
      vi.stubGlobal("requestAnimationFrame", (f: () => void) => {
        f();
        return 0;
      });
      screen.close();
      screen = new Screen(canvas, video, (m) => asked.push(m), () => ready++);
    });
    const size = () => `${canvas.width}x${canvas.height}`;

    it("the decoder is given back, and the last picture stays until the relay has a newer one", async () => {
      screen.begin(h264);
      await settle();
      screen.picture(picture(1, true));
      decoders[0]!.output({ close() {} });
      expect(size()).toBe("402x874");
      screen.use("both");
      screen.picture(picture(2));
      expect(decoders[0]!.queue).toEqual(["key 1", "delta 2"]);
      screen.use("direct");
      expect([video.style.opacity, decoders[0]!.state]).toEqual(["1", "closed"]);
      screen.picture(picture(3)); // it was on its way
      await settle();
      expect(decoders).toHaveLength(1);

      screen.use("relay");
      expect([video.style.opacity, drawn.at(-1)]).toEqual(["", { from: video, size: "402x874" }]);
      [picture(700, true), picture(701)].forEach((p) => screen.picture(p));
      await settle();
      expect(decoders[1]!.queue).toEqual(["key 700", "delta 701"]);
      expect(asked, "a gap in the numbers is none in the line").toEqual([]);
    });

    it("the glass turns with the video, and does not shrink with it", async () => {
      Object.assign(canvas, { width: 402, height: 874 });
      screen.begin(h264);
      sizes = { videoWidth: 201, videoHeight: 437 };
      video.dispatchEvent(new Event("resize"));
      screen.use("direct");
      expect(size()).toBe("402x874");
      sizes = { videoWidth: 874, videoHeight: 402 };
      screen.begin({ ...h264, width: 874, height: 402 });
      expect(size(), "the video has not turned yet").toBe("402x874");
      video.dispatchEvent(new Event("resize"));
      expect(size()).toBe("874x402");
      screen.use("relay");
      expect(drawn.at(-1)!.size).toBe("874x402");
      sizes = { videoWidth: 0, videoHeight: 0 };
      video.dispatchEvent(new Event("resize"));
      expect(size()).toBe("874x402");
      await settle();
      expect(decoders, "none before the relay has a picture").toHaveLength(0);
    });

    it("a browser without WebCodecs asks for nothing while there is H.264 for the direct way", async () => {
      supported = false;
      screen.begin({ ...h264, codec: "jpeg" });
      screen.use("both");
      screen.begin(h264);
      await settle();
      [picture(1, true), picture(2)].forEach((p) => screen.picture(p));
      await settle();
      screen.use("direct");
      screen.use("relay");
      await settle();
      expect(asked).toEqual([]);
      // The device has gone back to JPEG by itself. If it had not, the page would say so.
      screen.picture(picture(3, true));
      await settle();
      expect(asked).toEqual([{ t: "codec", want: "jpeg" }]);
    });
  });

  // A browser draws nothing in a tab that is not seen, and the title of the tab has to change there.
  it("says that a picture is there before it is drawn", async () => {
    vi.stubGlobal("requestAnimationFrame", () => 1);
    screen.begin(h264);
    await settle();
    expect(ready).toBe(0);
    decoders[0]!.output({ close() {} });
    expect(ready).toBe(1);
  });

  it("a slow browser skips to the next key frame", async () => {
    screen.begin(h264);
    await settle();
    screen.picture(picture(1, true));
    decoders[0]!.decodeQueueSize = 20;
    [picture(2), picture(3)].forEach((p) => screen.picture(p));
    decoders[0]!.decodeQueueSize = 0;
    [picture(4), picture(5, true), picture(6)].forEach((p) => screen.picture(p));
    expect(decoders[0]!.queue).toEqual(["key 1", "key 5", "delta 6"]);
    expect(asked).toEqual([{ t: "quality", kbps: 1500 }, { t: "keyframe" }]);
  });

  // A decoder that does not get its frames back stops after a few of them.
  it("closes each frame, once, drawn or not", async () => {
    let draw = () => {};
    vi.stubGlobal("requestAnimationFrame", (f: () => void) => {
      draw = f;
      return 1;
    });
    screen.begin(h264);
    await settle();
    const seen = { close: vi.fn() };
    decoders[0]!.output(seen);
    expect(seen.close).not.toHaveBeenCalled();
    draw();
    expect(seen.close).toHaveBeenCalledOnce();

    const frames = [0, 1, 2].map(() => ({ close: vi.fn() }));
    frames.slice(0, 2).forEach((f) => decoders[0]!.output(f));
    expect(frames[0]!.close).toHaveBeenCalledOnce();
    screen.close();
    decoders[0]!.output(frames[2]!);
    for (const f of frames) expect(f.close).toHaveBeenCalledOnce();
  });

  it("a relay that paces needs no word about pictures that are missing, and still one about a slow browser", async () => {
    screen.begin(h264);
    await settle();
    screen.paced(true);
    [picture(1, true), picture(9)].forEach((p) => screen.picture(p));
    expect(asked).toEqual([]);
    decoders[0]!.decodeQueueSize = 20;
    screen.picture(picture(10));
    expect(asked[0]).toEqual({ t: "quality", kbps: 1500 });
  });

  it("smaller pictures on a slow line, and larger ones when it is good for a while", () => {
    const rates: number[] = [];
    const r = new Rate((kbps) => rates.push(kbps));
    let n = 0;
    r.picture(++n, 100_000);
    r.picture((n += 5), 100_100);
    expect(rates).toEqual([1500]);
    r.picture((n += 5), 101_000); // the answer to the first one may still be on its way
    expect(rates).toEqual([1500]);
    r.picture((n += 5), 104_000);
    r.picture(++n, 110_000);
    r.picture(++n, 130_000);
    r.picture(++n, 151_000);
    r.again();
    r.picture(7, 152_000); // a new connection
    r.picture(2 ** 32 - 1, 200_000);
    r.again();
    r.picture(2 ** 32 - 1, 200_100);
    r.picture(0, 200_200); // the numbers go round
    expect(rates).toEqual([1500, 800, 1500, 3000, 1500]);
  });
});
