/** The direct way as the page decides it, with a made-up WebRTC. web/tests/demo/direct.journey.ts has the real one. */
import { readFileSync } from "node:fs";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { endOf, lineOf, offerOf, placeOf } from "@/lib/demo/description";
import type { End, ToServer } from "@/lib/demo/protocol";
import { Ways } from "@/lib/demo/ways";

const { vectors, sdp } = JSON.parse(readFileSync(path.resolve(__dirname, "../../../docs/contracts/demo-v1/vectors.json"), "utf8")) as {
  vectors: { name: string; text: string }[];
  sdp: { offer: { from: string; sdp: string[] }; answer: { from: string; sdp: string[] }; candidate: { from: string; line: string } };
};
const vector = <T>(name: string) => JSON.parse(vectors.find((v) => v.name === name)!.text) as T;
const text = (lines: string[]) => lines.map((l) => `${l}\r\n`).join("");
const offer = vector<{ t: "offer"; try: number } & End>(sdp.offer.from);
const answer = vector<{ t: "answer"; try: number } & End>(sdp.answer.from);

describe("the descriptions of the contract", () => {
  it("the page writes the one of the device itself", () => {
    expect(offerOf(offer)).toBe(text(sdp.offer.sdp));
  });

  it("the page takes three fields out of its own, and nothing else", () => {
    const { ufrag, pwd, fingerprint } = answer;
    expect(endOf(text(sdp.answer.sdp))).toEqual({ ufrag, pwd, fingerprint });
    expect(endOf(text(sdp.answer.sdp).replaceAll("B1", "b1"))).toEqual({ ufrag, pwd, fingerprint });
    expect(endOf(text(sdp.answer.sdp).replaceAll("sha-256", "sha-1"))).toBeUndefined();
  });

  it("a candidate is an address and a port", () => {
    const c = vector<{ ip: string; port: number }>(sdp.candidate.from);
    expect(lineOf(c)).toBe(sdp.candidate.line);
    expect(placeOf(sdp.candidate.line)).toEqual({ ip: c.ip, port: c.port });
    expect(placeOf("candidate:1 1 UDP 1 2001:db8::9 50000 typ srflx raddr 192.168.1.5 rport 4")).toEqual({ ip: "2001:db8::9", port: 50000 });
    for (const line of [
      "", // the last one
      "candidate:1 1 udp 2113937151 0d5a3f0e-1b7c-4c51-9f0e-0a4c1f6d2b11.local 50000 typ host",
      "candidate:1 1 tcp 1518280447 198.51.100.9 9 typ host tcptype active",
    ]) {
      expect(placeOf(line), line).toBeUndefined();
    }
  });
});

class Channel {
  readyState = "connecting";
  bufferedAmount = 0;
  sent: string[] = [];
  onopen?: () => void;
  onmessage?: (e: { data: unknown }) => void;
  onclose?: () => void;
  constructor(readonly label: string, readonly options: object) {}
  send(m: string) {
    this.sent.push(m);
  }
}

class Peer {
  static all: Peer[] = [];
  static takes = "recvonly";
  hands!: Channel;
  told: string[] = [];
  closed = false;
  connectionState = "new";
  localDescription = { sdp: text(sdp.answer.sdp) };
  receiver = {};
  ontrack?: (e: object) => void;
  onicecandidate?: (e: object) => void;
  onconnectionstatechange?: () => void;
  constructor(readonly options: RTCConfiguration) {
    if (JSON.stringify(options).includes("no server")) throw new SyntaxError("that is no server");
    Peer.all.push(this);
  }
  createDataChannel(label: string, options: object) {
    return (this.hands = new Channel(label, options));
  }
  async setRemoteDescription(d: { sdp: string }) {
    this.told.push(d.sdp);
  }
  async createAnswer() {
    return {};
  }
  async setLocalDescription() {
    this.onicecandidate!({ candidate: { candidate: sdp.candidate.line } }); // before the answer is on its way
  }
  getTransceivers() {
    return [{ currentDirection: Peer.takes }];
  }
  async addIceCandidate({ candidate }: { candidate: string }) {
    this.told.push(candidate);
  }
  close() {
    this.closed = true;
  }
}

describe("both ways", () => {
  let said: ToServer[];
  let routes: string[];
  let doubts: number;
  let video: HTMLVideoElement;
  let first: (now?: number, frame?: { receiveTime: number }) => void;
  let ways: Ways;
  const play = vi.fn();
  const peer = () => Peer.all.at(-1)!;
  const settle = () => vi.advanceTimersByTimeAsync(0);
  const visible = (now: boolean) => {
    vi.spyOn(document, "visibilityState", "get").mockReturnValue(now ? "visible" : "hidden");
    document.dispatchEvent(new Event("visibilitychange"));
  };
  const make = (wanted = true) => {
    ways?.close();
    said = [];
    routes = [];
    doubts = 0;
    ways = new Ways(video, (m) => said.push(m), (r) => routes.push(r), wanted, () => doubts++);
  };
  const allowed = (stun = ["stun.example:3478"]) => ways.message({ t: "ways", direct: true, stun });
  const begins = () => {
    allowed();
    ways.picture();
  };
  const offers = async (id = 1) => {
    ways.message({ ...offer, try: id });
    await settle();
  };
  const opens = () => {
    peer().hands.readyState = "open";
    peer().hands.onopen!();
  };
  const sees = () => {
    peer().ontrack!({ track: {}, receiver: peer().receiver });
    first();
  };
  const alive = (n = 17) => peer().hands.onmessage!({ data: `{"t":"alive","n":${n}}` });
  const touch: ToServer = { t: "touch", phase: "down", x: 0.5, y: 0.25, id: 0 };

  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("RTCPeerConnection", Peer);
    vi.stubGlobal("MediaStream", class {});
    Peer.all = [];
    Peer.takes = "recvonly";
    play.mockReset().mockResolvedValue(undefined);
    video = document.createElement("video");
    Object.assign(video, { play, requestVideoFrameCallback: (f: typeof first) => (first = f) });
    Object.defineProperty(video, "srcObject", { value: null, writable: true });
    make();
  });
  afterEach(() => {
    ways.close();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("a try begins when the relay allows it and a picture is there, and not in a tab that nobody sees", () => {
    ways.picture();
    expect(said).toEqual([]);
    visible(false);
    allowed();
    expect(said).toEqual([]);
    visible(true);
    expect(said).toEqual([{ t: "direct", try: 1 }]);
    ways.picture();
    allowed(); // it says it again
    expect(said).toHaveLength(1);
    expect(routes).toEqual(["both"]);
  });

  it("no try for whoever does not want it, and in a browser without WebRTC", () => {
    make(false);
    begins();
    vi.stubGlobal("RTCPeerConnection", undefined);
    make();
    begins();
    expect([said, routes]).toEqual([[], []]);
  });

  it("answers an offer, and names its places only after that", async () => {
    begins();
    ways.message({ ...offer, try: 7 }); // of nobody
    ways.message({ t: "candidate", try: 1, ip: "203.0.113.7", port: 50000 }); // before the offer
    await settle();
    expect(Peer.all).toHaveLength(0);
    await offers();
    ways.message({ t: "candidate", try: 1, ip: "203.0.113.8", port: 50001 });
    ways.message({ t: "candidate", try: 2, ip: "203.0.113.9", port: 50001 });
    await offers(); // a second one of the same try
    expect(Peer.all).toHaveLength(1);
    expect(peer().options).toEqual({ iceServers: [{ urls: ["stun:stun.example:3478"] }], bundlePolicy: "max-bundle" });
    expect([peer().hands.label, peer().hands.options]).toEqual(["hands", { negotiated: true, id: 0, ordered: false, maxRetransmits: 0 }]);
    expect(said).toEqual([{ t: "direct", try: 1 }, answer, vector(sdp.candidate.from)]);
    expect(peer().told).toEqual([text(sdp.offer.sdp), lineOf({ ip: "203.0.113.8", port: 50001 })]);
  });

  it("tells the device at most 8 places", async () => {
    begins();
    await offers();
    for (let port = 50000; port < 50020; port++) peer().onicecandidate!({ candidate: { candidate: lineOf({ ip: "198.51.100.9", port }) } });
    peer().onicecandidate!({ candidate: null });
    await settle();
    expect(said.filter((m) => m.t === "candidate")).toHaveLength(8);
  });

  it("what he does goes over both ways with one number, and the rest through the relay alone", async () => {
    begins();
    ways.send(touch); // the device has not answered yet, so it could count in an older try
    await offers();
    ways.send(touch); // the channel is not open yet
    opens();
    ways.send({ t: "text", text: "a" });
    peer().hands.bufferedAmount = 1 << 20;
    ways.send({ t: "key", key: "enter" }); // too much lies there
    peer().hands.bufferedAmount = 0;
    ways.send({ t: "stay" });
    ways.send({ t: "restart" });
    ways.send({ t: "link", id: 1, link: "example:a" });
    expect(said.filter((m) => !["direct", "answer", "candidate"].includes(m.t))).toEqual([
      touch, { ...touch, n: 1 }, { t: "text", text: "a", n: 2 }, { t: "key", key: "enter", n: 3 }, { t: "stay" }, { t: "restart", n: 4 },
      { t: "link", id: 1, link: "example:a", n: 5 },
    ]);
    expect(peer().hands.sent).toEqual(['{"t":"text","text":"a","n":2}', '{"t":"restart","n":4}', '{"t":"link","id":1,"link":"example:a","n":5}']);
  });

  it("goes over when the first picture is seen, and back when it hears nothing for 0.7 s", async () => {
    begins();
    await offers();
    opens();
    expect(said.filter((m) => m.t === "way")).toEqual([]);
    sees();
    expect(play).toHaveBeenCalledOnce();
    expect(peer().receiver).toEqual({ jitterBufferTarget: 0, playoutDelayHint: 0 });
    expect(said.at(-1)).toEqual({ t: "way", try: 1, way: "direct" });
    // For longer than a try may last without a picture.
    for (let i = 0; i < 40; i++) {
      vi.advanceTimersByTime(500);
      alive(i);
    }
    expect(peer().hands.sent.at(-1), "back as it was").toBe('{"t":"alive","n":39}');
    peer().hands.onmessage!({ data: '{"t":"x"}' });
    expect(peer().hands.sent).toHaveLength(40);
    vi.advanceTimersByTime(699);
    expect([routes, doubts]).toEqual([["both", "direct"], 0]);
    said = [];
    vi.advanceTimersByTime(1);
    // It had worked, so the next one is tried at once, and goes on with the same line.
    expect(said).toEqual([{ t: "way", try: 1, way: "relay" }, { t: "direct", try: 2, goes_on: 1 }]);
    expect([routes, doubts]).toEqual([["both", "direct", "relay", "both"], 1]);
  });

  it("notices it sooner when the device says that it speaks ten times a second, and a picture that comes is a word too", async () => {
    begins();
    await offers();
    opens();
    let rtpTimestamp = 1;
    Object.assign(peer().receiver, { getSynchronizationSources: () => [{ rtpTimestamp }] });
    sees();
    peer().hands.onmessage!({ data: '{"t":"alive","n":1,"every":100}' });
    for (let i = 0; i < 20; i++) {
      vi.advanceTimersByTime(400);
      rtpTimestamp += 3000;
    }
    vi.advanceTimersByTime(500);
    expect([routes, doubts]).toEqual([["both", "direct"], 0]);
    vi.advanceTimersByTime(50);
    expect([routes, doubts]).toEqual([["both", "direct", "relay"], 1]);
  });

  /** A line that has worked, and then falls silent. */
  const loses = async (after = 500) => {
    begins();
    await offers();
    opens();
    sees();
    for (let i = 0; i < after; i += 500) {
      vi.advanceTimersByTime(500);
      alive(i);
    }
    vi.advanceTimersByTime(700);
  };

  it("another way for the same line: nothing is made anew, and he is counted from 1", async () => {
    await loses(10_000);
    const line = peer();
    expect([line.closed, Boolean(video.srcObject), said.at(-1)]).toEqual([false, true, { t: "direct", try: 2, goes_on: 1 }]);
    ways.send(touch); // the device has not answered yet
    expect(said.at(-1)).toEqual(touch);
    vi.advanceTimersByTime(3_000); // no word comes, and that is no news
    expect(routes.at(-1)).toBe("both");
    said = [];
    line.told = [];
    line.hands.sent = [];
    const old = first;
    ways.message({ ...offer, try: 2, goes_on: 1 });
    await settle();
    ways.message({ t: "candidate", try: 2, ip: "203.0.113.8", port: 50001 });
    await settle();
    expect(Peer.all).toHaveLength(1);
    expect(line.told).toEqual([text(sdp.offer.sdp), lineOf({ ip: "203.0.113.8", port: 50001 })]);
    expect(said).toEqual([{ ...answer, try: 2 }, { ...vector<object>(sdp.candidate.from), try: 2 }]);
    ways.send(touch);
    expect(said.at(-1)).toEqual({ ...touch, n: 1 });
    // Something of the try before may still be on its way in the same channel, so each says to which it belongs.
    expect(JSON.parse(line.hands.sent.at(-1)!)).toEqual({ ...touch, n: 1, try: 2 });
    old(); // of the way before
    first(0, { receiveTime: performance.now() - 1 }); // that one too: the tab has not shown it yet
    expect(routes.at(-1)).toBe("both");
    first(0, { receiveTime: performance.now() });
    expect([routes.at(-1), said.at(-1)]).toEqual(["direct", { t: "way", try: 2, way: "direct" }]);
    // And again. The device knows the line by the try that has made it.
    vi.advanceTimersByTime(700);
    vi.advanceTimersByTime(5_000);
    expect(said.at(-1)).toEqual({ t: "direct", try: 3, goes_on: 1 });
    ways.message({ ...offer, try: 3 }); // the device has begun anew, and does not know it any more
    await settle();
    expect([Peer.all.length, line.closed, peer().closed]).toEqual([2, true, false]);
  });

  it("a line that has lost its way is kept for 28 s, and one that breaks meanwhile no longer", async () => {
    await loses();
    visible(false);
    vi.advanceTimersByTime(27_999);
    expect(peer().closed).toBe(false);
    Object.assign(peer(), { connectionState: "failed" }).onconnectionstatechange!(); // it has no way, and nobody has said another thing
    expect(peer().closed).toBe(false);
    vi.advanceTimersByTime(1);
    expect([peer().closed, video.srcObject]).toEqual([true, null]);
    visible(true);
    expect(said.at(-1)).toEqual({ t: "direct", try: 2 });

    make();
    await loses();
    peer().hands.onclose!(); // the device has given it up
    expect([peer().closed, routes.at(-1)]).toEqual([true, "relay"]);
    vi.advanceTimersByTime(5_000);
    expect(said.at(-1)).toEqual({ t: "direct", try: 2 });
  });

  it("after one that was soon gone it waits for 5 s", async () => {
    await loses();
    expect(said.at(-1)).toEqual({ t: "way", try: 1, way: "relay" });
    vi.advanceTimersByTime(4_999);
    expect(routes.at(-1)).toBe("relay");
    vi.advanceTimersByTime(1);
    expect(said.at(-1)).toEqual({ t: "direct", try: 2, goes_on: 1 });
  });

  it("the last picture is still in the video when the glass goes back", async () => {
    const had: unknown[] = [];
    ways.close();
    ways = new Ways(video, (m) => said.push(m), () => had.push(Boolean(video.srcObject)), true);
    begins();
    await offers();
    sees();
    ways.close();
    expect([had, video.srcObject]).toEqual([[false, true, true], null]);
  });

  it("without a picture in 10 s it is over, and the next one is a minute later", async () => {
    begins();
    await offers();
    opens();
    for (let i = 0; i < 19; i++) {
      vi.advanceTimersByTime(500);
      alive();
    }
    vi.advanceTimersByTime(499);
    expect(routes).toEqual(["both"]);
    vi.advanceTimersByTime(1);
    expect(said.at(-1)).toEqual({ t: "way", try: 1, way: "relay" });
    first?.(); // too late
    vi.advanceTimersByTime(59_999);
    expect([routes, said.at(-1)]).toEqual([["both", "relay"], { t: "way", try: 1, way: "relay" }]);
    vi.advanceTimersByTime(1);
    expect(said.at(-1)).toEqual({ t: "direct", try: 2 });
  });

  it("a try that nobody looked at says nothing about his network", () => {
    begins();
    visible(false);
    vi.advanceTimersByTime(10_000);
    expect(said.at(-1)).toEqual({ t: "way", try: 1, way: "relay" });
    vi.advanceTimersByTime(5_000);
    visible(true);
    expect(said.at(-1)).toEqual({ t: "direct", try: 2 });
  });

  it.each([
    ["the device", () => ways.message({ t: "way", try: 1, way: "relay" })],
    ["the operator", () => ways.message({ t: "ways", direct: false })],
    ["the browser", () => { Object.assign(peer(), { connectionState: "failed" }).onconnectionstatechange!(); }],
    ["the channel", () => peer().hands.onclose!()],
  ])("%s ends it at once", async (who, end) => {
    begins();
    await offers();
    sees();
    ways.message({ t: "way", try: 1, way: "direct" }); // only the page says that
    ways.message({ t: "way", try: 4, way: "relay" });
    expect(routes).toEqual(["both", "direct"]);
    end();
    // The line is of use for as long as nobody has said that it is not.
    expect([routes.at(-1), peer().closed]).toEqual(["relay", who === "the operator"]);
    // The device need not hear what it has said itself.
    expect(said.at(-1)).toEqual({ t: "way", try: 1, way: who === "the device" ? "direct" : "relay" });
    said = [];
    vi.advanceTimersByTime(5_000);
    expect(said).toEqual(who === "the operator" ? [] : [{ t: "direct", try: 2, goes_on: 1 }]);
  });

  it("ends with the connection to the relay, and begins with the next one", async () => {
    begins();
    await offers();
    sees();
    said = [];
    ways.anew();
    expect([said, routes.at(-1), peer().closed]).toEqual([[], "relay", false]);
    allowed();
    expect(said, "no picture yet").toEqual([]);
    ways.picture();
    expect(said, "at once, and never a number twice").toEqual([{ t: "direct", try: 2, goes_on: 1 }]);
  });

  it("10 tries in one connection", () => {
    begins();
    vi.advanceTimersByTime(3_600_000);
    expect(said.filter((m) => m.t === "direct")).toHaveLength(10);
    ways.anew();
    begins();
    expect(said.at(-1)).toEqual({ t: "direct", try: 11 });
  });

  it("a browser that cannot show such a picture tries it once", async () => {
    Peer.takes = "inactive";
    begins();
    await offers();
    expect(said).toEqual([{ t: "direct", try: 1 }, { t: "way", try: 1, way: "relay" }]);
    vi.advanceTimersByTime(3_600_000);
    expect(said).toHaveLength(2);
  });

  it("a browser that takes no such server stays on the relay", async () => {
    allowed(["no server"]);
    ways.picture();
    await offers();
    vi.advanceTimersByTime(3_600_000);
    expect(said).toEqual([{ t: "direct", try: 1 }, { t: "way", try: 1, way: "relay" }]);
  });

  it("a phone that saves power starts the video with his next tap", async () => {
    play.mockRejectedValueOnce(new DOMException("", "NotAllowedError"));
    begins();
    await offers();
    peer().ontrack!({ track: {}, receiver: {} });
    await settle();
    expect(play).toHaveBeenCalledOnce();
    document.body.click();
    document.body.click();
    expect(play).toHaveBeenCalledTimes(2);
  });

  it("starts the video again that the phone has paused, when he is back and only while the line lasts", async () => {
    begins();
    await offers();
    peer().ontrack!({ track: {}, receiver: {} });
    await settle();
    let paused = true;
    Object.defineProperty(video, "paused", { get: () => paused });
    visible(false);
    video.dispatchEvent(new Event("pause"));
    expect(play).toHaveBeenCalledOnce();
    visible(true);
    expect(play).toHaveBeenCalledTimes(2);
    video.dispatchEvent(new Event("pause")); // a call came
    expect(play).toHaveBeenCalledTimes(3);
    paused = false;
    visible(true);
    expect(play).toHaveBeenCalledTimes(3);
    paused = true;
    ways.close();
    visible(true);
    video.dispatchEvent(new Event("pause"));
    expect(play).toHaveBeenCalledTimes(3);
  });

  it("an older browser says with its first data that the picture is there", async () => {
    Object.assign(video, { requestVideoFrameCallback: undefined });
    begins();
    await offers();
    peer().ontrack!({ track: {}, receiver: {} });
    expect(routes).toEqual(["both"]);
    video.dispatchEvent(new Event("loadeddata"));
    expect(routes).toEqual(["both", "direct"]);
  });

  it("says goodbye when the page is left, and nothing after that", async () => {
    begins();
    await offers();
    ways.close();
    expect([said.at(-1), peer().closed]).toEqual([{ t: "way", try: 1, way: "relay" }, true]);
    const { length } = said;
    vi.advanceTimersByTime(3_600_000);
    visible(true);
    expect(said).toHaveLength(length);
  });
});
