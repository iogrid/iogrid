/** The page and the contract (docs/contracts/demo-v1), and each word of the servers. */
import { readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Fingers } from "@/lib/demo/fingers";
import { KeyFinger } from "@/lib/demo/key-finger";
import { isLost, keyMessage, readMessage, readPicture, textMessages, typed, type DemoState, type ToServer } from "@/lib/demo/protocol";
import { REASONS, REFUSALS, clock, untilWhen, waitingFor } from "@/lib/demo/words";

const root = path.resolve(__dirname, "../../..");
const read = (file: string) => readFileSync(path.join(root, file), "utf8");

interface Vector {
  name: string;
  from: "visitor" | "device";
  text?: string;
  hex?: string;
  does: "pass" | "drop" | "close";
  out?: string;
}
const { vectors: common, relay } = JSON.parse(read("docs/contracts/demo-v1/vectors.json")) as {
  vectors: Vector[];
  relay: { name: string; to: "visitor" | "device"; text: string }[];
};
const { vectors: ofPhones } = JSON.parse(read("docs/contracts/demo-v1/vectors-platform.json")) as { vectors: Vector[] };
const vectors = [...common, ...ofPhones];
const bytes = (hex: string) => Uint8Array.from(hex.match(/../g)!, (b) => parseInt(b, 16)).buffer;

describe("the contract", () => {
  const passed = vectors.filter((v) => v.from === "device" && v.does === "pass");
  it.each(passed.filter((v) => v.text))("the page reads: $name", ({ text, out }) => {
    expect(readMessage(out ?? text!)).toEqual(JSON.parse(out ?? text!));
  });
  it.each(relay.filter((v) => v.to === "visitor"))("the page reads from the relay: $name", ({ text }) => {
    expect(readMessage(text)).toEqual(JSON.parse(text));
  });
  it.each(passed.filter((v) => v.hex))("the page reads: $name", ({ hex, out }) => {
    const raw = bytes(out ?? hex!);
    const p = readPicture(raw)!;
    const head = new DataView(raw);
    expect([p.jpeg, p.key, p.number, p.data.length]).toEqual([
      head.getUint8(0) === 2, (head.getUint8(1) & 1) === 1, head.getUint32(4), raw.byteLength - 16]);
    expect(p.time).toBeGreaterThan(1e7 - 1);
  });

  // Each message that the page can send, once.
  const sent: ToServer[] = [
    { t: "touch", phase: "down", x: 0.5, y: 0.25, id: 0 },
    { t: "touch", phase: "move", x: 0, y: 1, id: 1 },
    { t: "touch", phase: "up", x: 0.5, y: 0.25, id: 0 },
    { t: "key", key: "enter" }, { t: "key", key: "arrow-left" }, { t: "button", name: "home" },
    { t: "rotate", to: "landscape" }, { t: "restart" }, { t: "quality", kbps: 1500 }, { t: "codec", want: "jpeg" },
    { t: "zone", name: "Asia/Muscat" }, { t: "keyframe" }, { t: "line" }, { t: "text", text: 'Grüße "1" <b> 👋' },
    { t: "touch", phase: "down", x: 0.5, y: 0.25, id: 0, n: 1 }, { t: "text", text: "hello", n: 4294967295 }, { t: "key", key: "enter", n: 3 },
    { t: "button", name: "home", n: 4 }, { t: "rotate", to: "landscape", n: 5 }, { t: "restart", n: 6 },
    { t: "direct", try: 1 }, { t: "direct", try: 2, goes_on: 1 }, { t: "candidate", try: 1, ip: "198.51.100.9", port: 61000 },
    { t: "answer", try: 1, ufrag: "ViS/", pwd: "visitor+Visitor/123456", fingerprint: Array(32).fill("B1").join(":") },
    { t: "way", try: 1, way: "direct" }, { t: "way", try: 1, way: "relay" }, { t: "button", name: "back" },
    { t: "link", id: 3, link: "example://connect?to=a&ask=b" }, { t: "link", id: 5, link: "example://a?b='\"$(id)`id`;&|<>\\*~#" },
  ];
  it.each(sent)("the relay passes on: %j", (m) => {
    const same = vectors.filter((v) => v.from === "visitor" && v.does === "pass" && !v.out && v.text)
      .map((v) => JSON.parse(v.text!) as unknown);
    expect(same).toContainEqual(m);
  });

  it("a phone that the contract does not know is none here either", () => {
    const closed = ofPhones.filter((v) => v.from === "device" && v.does === "close");
    expect(closed.length).toBeGreaterThan(1);
    // The empty word: the relay ends such a connection, so it never comes here.
    for (const { text, name } of closed) if (name !== "an empty platform") expect(readMessage(text!), name).toBeNull();
  });

  it("the page drops what it does not know", () => {
    for (const raw of ["", "x", "null", "[]", "1", '{"t":"run"}', '{"t":"toString"}', '{"t":"keyboard"}', '{"t":"demo","state":"running"}',
      '{"t":"hello","width":0,"height":1,"codec":"jpeg","device":""}', '{"t":"ways"}', '{"t":"ways","direct":true}',
      '{"t":"ways","direct":true,"stun":[1]}', '{"t":"offer","try":1}', '{"t":"way","try":1,"way":"x"}', '{"t":"candidate","try":1,"ip":"x"}',
      '{"t":"link","id":1}', '{"t":"link","id":1,"is":"example://a"}']) {
      expect(readMessage(raw), raw).toBeNull();
    }
    expect(readPicture(new ArrayBuffer(16))).toBeNull();
    expect(readPicture(bytes("03010000000000070000000000989680000000016742"))).toBeNull();
  });
});

describe("typing", () => {
  it("a long text goes in parts that the relay takes", () => {
    const long = "👋\u0001ü".repeat(500);
    const parts = textMessages(long);
    expect(parts.map((m) => (m.t === "text" ? m.text : "")).join("")).toBe(long);
    for (const m of parts) expect(new TextEncoder().encode(JSON.stringify(m)).length).toBeLessThan(4096);
    expect(textMessages("")).toEqual([]);
    expect(textMessages("a\r\nb")).toEqual([{ t: "text", text: "a\nb" }]);
  });

  it("a text field that changes becomes keys", () => {
    const del: ToServer = { t: "key", key: "delete" };
    expect(typed("", "a")).toEqual([{ t: "text", text: "a" }]);
    expect(typed("ab", "a")).toEqual([del]);
    expect(typed("👋", "")).toEqual([del]);
    // One letter for a person and for iOS: a flag, a hand with a colour, a family.
    for (const one of ["🇩🇪", "👍🏽", "👨‍👩‍👧"]) expect(typed(`a${one}`, "a"), one).toEqual([del]);
    expect(typed("👍", "👍🏽")).toEqual([del, { t: "text", text: "👍🏽" }]);
    // iOS takes each mark alone in Arabic, Hebrew, Hindi and Thai, but not the one of a Latin letter.
    for (const two of ["\u0628\u064e", "\u05e9\u05c1", "\u0915\u093f", "\u0e01\u0e34"]) expect(typed(two, ""), two).toEqual([del, del]);
    expect(typed("e\u0301", "")).toEqual([del]);
    expect(typed("\u0628\u064e", "\u0628")).toEqual([del]);
    // A phone puts in another word.
    expect(typed("teh", "the ")).toEqual([del, del, { t: "text", text: "he " }]);
    expect(typed("same", "same")).toEqual([]);
  });

  const key = (k: Partial<KeyboardEvent>) =>
    keyMessage({ key: "a", altKey: false, ctrlKey: false, metaKey: false, isComposing: false, getModifierState: () => false, ...k });
  it("keys", () => {
    expect(key({})).toEqual({ t: "text", text: "a" });
    expect(key({ key: "Backspace" })).toEqual({ t: "key", key: "delete" });
    expect(key({ key: "\u0644\u0627" })).toEqual({ t: "text", text: "\u0644\u0627" }); // one key in Arabic
    expect(key({ key: "@", altKey: true })).toEqual({ t: "text", text: "@" });
    expect(key({ key: "ArrowLeft" })).toEqual({ t: "key", key: "arrow-left" });
    expect(key({ key: "ArrowLeft", altKey: true })).toBeNull();
    // The way out for whoever has no mouse.
    expect(key({ key: "Tab" })).toBeNull();
    for (const k of [{ ctrlKey: true }, { metaKey: true }, { isComposing: true }, { key: "Shift" }, { key: "Dead" }, { key: "F5" }]) {
      expect(key(k)).toBeNull();
    }
    expect(key({ key: "@", ctrlKey: true, getModifierState: (m: string) => m === "AltGraph" })).toEqual({ t: "text", text: "@" });
  });

  it("a letter that the browser still puts together reaches only a text field", () => {
    expect([{ key: "Process", isComposing: false }, { key: "n", isComposing: true }].map(isLost)).toEqual([true, true]);
    expect(["ü", "\u0634", "Shift", "Dead", "Unidentified"].map((k) => isLost({ key: k, isComposing: false }))).toEqual(Array(5).fill(false));
  });
});

describe("fingers", () => {
  const setup = () => {
    const sent: ToServer[] = [];
    const pairs: number[] = [];
    const f = new Fingers(() => new DOMRect(100, 50, 200, 400), (m) => sent.push(m), (p) => pairs.push(p.length));
    return { f, sent, pairs };
  };
  const at = (clientX: number, clientY: number, more = {}) => ({ pointerId: 1, clientX, clientY, altKey: false, ...more });

  it("a place is a part of the picture, and never outside", () => {
    const { f, sent } = setup();
    f.move(at(150, 150)); // nothing is down
    f.press(at(150, 150));
    f.lift(at(0, 0));
    f.press(at(150, 150));
    f.move(at(999, -9)); // too early for a message of its own, and still the place of the end
    f.liftAll();
    expect(sent).toEqual([
      { t: "touch", phase: "down", x: 0.25, y: 0.25, id: 0 }, { t: "touch", phase: "up", x: 0.25, y: 0.25, id: 0 },
      { t: "touch", phase: "down", x: 0.25, y: 0.25, id: 0 }, { t: "touch", phase: "up", x: 1, y: 0, id: 0 },
    ]);
  });

  it("a finger that stops is still told where it stopped", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
    try {
      const { f, sent } = setup();
      const ys = () => sent.map((m) => m.t === "touch" && `${m.phase} ${m.y}`);
      f.press(at(200, 50));
      for (const y of [90, 130, 170]) f.move(at(200, y));
      expect(ys()).toEqual(["down 0"]);
      vi.advanceTimersByTime(16);
      expect(ys()).toEqual(["down 0", "move 0.3"]); // one message, and the newest place
      f.move(at(200, 250));
      f.lift(at(200, 250));
      vi.advanceTimersByTime(100);
      expect(ys()).toEqual(["down 0", "move 0.3", "up 0.5"]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("beside the picture a tap is nothing, and a pull begins at the edge", () => {
    const { f, sent } = setup();
    f.press(at(20, 250));
    f.move(at(25, 252));
    f.lift(at(25, 252));
    expect(sent).toEqual([]);
    f.press(at(95, 250)); // a finger is wide: this one means the edge
    f.lift(at(95, 250));
    expect(sent.map((m) => m.t === "touch" && `${m.phase} ${m.x}`)).toEqual(["down 0", "up 0"]);
    sent.length = 0;
    f.press(at(20, 250));
    f.move(at(150, 250));
    f.lift(at(150, 250));
    expect(sent).toEqual([
      { t: "touch", phase: "down", x: 0, y: 0.5, id: 0 },
      { t: "touch", phase: "up", x: 0.25, y: 0.5, id: 0 },
    ]);
    f.press(at(20, 250));
    f.liftAll();
    f.move(at(150, 250));
    expect(sent).toHaveLength(2);
  });

  it("a second finger, and no third one", () => {
    const { f, sent } = setup();
    [1, 2, 3].forEach((pointerId) => f.press(at(200, 250, { pointerId })));
    f.lift({ pointerId: 1 });
    f.press(at(200, 250, { pointerId: 4 }));
    expect(sent.map((m) => m.t === "touch" && `${m.phase} ${m.id}`)).toEqual(["down 0", "down 1", "up 0", "down 0"]);
  });

  it("a mouse with Alt, or with the button, is two fingers", () => {
    const { f, sent, pairs } = setup();
    f.press(at(150, 150, { altKey: true }));
    f.lift({ pointerId: 1 });
    f.two = true;
    f.press(at(150, 150));
    expect(sent.slice(0, 4)).toEqual([
      { t: "touch", phase: "down", x: 0.25, y: 0.25, id: 0 }, { t: "touch", phase: "down", x: 0.75, y: 0.75, id: 1 },
      { t: "touch", phase: "up", x: 0.25, y: 0.25, id: 0 }, { t: "touch", phase: "up", x: 0.75, y: 0.75, id: 1 },
    ]);
    expect(sent).toHaveLength(6);
    expect(pairs).toEqual([2, 0, 2]);
  });
});

describe("the keys as a finger", () => {
  let sent: string[];
  let at: string;
  let finger: KeyFinger;
  const round = (n: number) => Math.round(n * 1000) / 1000;
  const press = (key: string, more = {}) => finger.press(key, { shiftKey: false, repeat: false, ...more });

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    sent = [];
    at = "";
    const place = () => new DOMRect(100, 50, 200, 400);
    const fingers = new Fingers(place, (m) => m.t === "touch" && sent.push(`${m.phase} ${round(m.x)} ${round(m.y)}`));
    finger = new KeyFinger(place, fingers, (p) => (at = `${round(p.x)} ${round(p.y)}`));
  });
  afterEach(() => void vi.useRealTimers());

  it("the arrows move the point, Enter taps there", () => {
    expect([press("arrow-right"), press("arrow-down")]).toEqual([true, true]);
    expect([at, sent]).toEqual(["0.525 0.513", []]); // the same way in both directions, in points
    expect(press("enter")).toBe(true);
    press("enter", { repeat: true });
    finger.lift();
    expect(sent).toEqual(["down 0.525 0.513", "up 0.525 0.513"]);
    expect([press("delete"), press("escape")]).toEqual([false, false]); // these are for the app
  });

  it("it goes faster while the key is held, and never out of the picture", () => {
    press("arrow-left", { repeat: true });
    expect(at).toBe("0.45 0.5");
    for (let i = 0; i < 50; i++) press("arrow-left", { repeat: true });
    for (let i = 0; i < 50; i++) press("arrow-down", { repeat: true });
    expect(at).toBe("0 1");
  });

  it("Enter and the arrows pull something", () => {
    press("enter");
    vi.advanceTimersByTime(30);
    press("arrow-up", { repeat: true });
    finger.lift();
    expect(sent).toEqual(["down 0.5 0.5", "move 0.5 0.475", "up 0.5 0.475"]);
  });

  it("Shift and an arrow swipe over more than half, and the finger rests at the end", () => {
    expect(press("arrow-left", { shiftKey: true })).toBe(true);
    vi.advanceTimersByTime(125);
    // One after the other.
    expect([press("arrow-left", { shiftKey: true }), press("arrow-down"), press("enter")]).toEqual([true, true, true]);
    finger.lift();
    vi.advanceTimersByTime(125);
    expect(sent.slice(0, 2)).toEqual(["down 0.6 0.5", "move 0.54 0.5"]);
    expect(sent.at(-1)).toBe("move 0 0.5");
    vi.advanceTimersByTime(100);
    expect(sent.at(-1)).toBe("move 0 0.5");
    vi.advanceTimersByTime(25);
    expect(sent.at(-1)).toBe("up 0 0.5");
    const { length } = sent;
    vi.advanceTimersByTime(1000);
    expect([sent.length, at]).toEqual([length, ""]); // the point stays where it was
  });

  it("a swipe begins at the point where there is room, also at the edge", () => {
    for (let i = 0; i < 20; i++) press("arrow-left", { repeat: true });
    press("arrow-right", { shiftKey: true });
    vi.advanceTimersByTime(1000);
    expect([sent[0], sent.at(-1)]).toEqual(["down 0 0.5", "up 0.6 0.5"]);
  });

  it("goes up when the keys go somewhere else", () => {
    press("arrow-up", { shiftKey: true });
    vi.advanceTimersByTime(50);
    finger.stop();
    expect(sent.at(-1)).toMatch(/^up/);
    const { length } = sent;
    vi.advanceTimersByTime(1000);
    expect(sent).toHaveLength(length);
    press("enter");
    finger.stop();
    expect(sent.slice(length)).toEqual(["down 0.5 0.5", "up 0.5 0.5"]);
  });
});

describe("words", () => {
  const go = read("coordinator/services/build-gateway/internal/demos/demos.go");
  const all = (pattern: RegExp) => [...go.matchAll(pattern)].map((m) => m[1]!);

  it("each reason of an end has its sentence", () => {
    const reasons = all(/\bReason = "([a-z_]+)"/g).filter((r) => !["paused", "app_gone"].includes(r)); // only an owner hears those (my-phones.test.tsx)
    expect(reasons.length).toBeGreaterThan(8);
    // The page knows this one before the service says it: it comes with the first phones that somebody pays for.
    const early = ["no_credit"].filter((r) => !reasons.includes(r));
    expect(Object.keys(REASONS).sort()).toEqual([...reasons, ...early].sort());
  });

  // demos.go gives a start back when no picture came and no visitor can have brought that about.
  it("promises a start back only where it is always given back", () => {
    const back = Object.entries(REASONS).filter(([, w]) => w.text.includes("does not count")).map(([r]) => r);
    expect(back.sort()).toEqual(["no_machine"]);
  });

  it("each refusal that a visitor can get has its sentence", () => {
    const maker = ["no_app", "build_not_ready", "too_many_links", "one_at_a_time", "app_too_large", "app_for_real_iphone", "app_wrong_processor", "app_needs_newer_android"];
    const others = ["not_found", "over", "lost", "key_spent", "saving"]; // they do not answer a start
    const start = all(/&Refusal\{"([a-z_]+)"/g).filter((c) => ![...maker, ...others].includes(c));
    expect(start.length).toBeGreaterThan(7);
    // The routes themselves say it, not demos.go.
    start.push(read("coordinator/services/build-gateway/internal/demos/http.go").match(/StatusRequestTimeout, "([a-z_]+)"/)![1]!);
    expect(Object.keys(REFUSALS).filter((c) => !["link_incomplete", "offline", "failed"].includes(c)).sort()).toEqual(start.sort());
  });

  it("beside the end stands what it does, and what a closed page does instead, as soon as the service has said it", () => {
    const deletes = "That deletes the phone, with everything in it.";
    const until = (state: object, page: "page" | "window" = "page") => untilWhen(state as DemoState, page);
    expect(untilWhen(undefined, "page"), "nothing is known yet").toBe(deletes);
    expect(until({})).toBe(
      `${deletes} If you only close this page, the phone goes on: open the same link in this browser to come back.`,
    );
    expect(until({}, "window")).toContain("If you only close this window, the phone goes on");
    expect(until({ away_seconds: 300 })).toBe(`${deletes} If you close this page, the demo ends soon after.`);
  });

  it("the state while waiting says only what was measured", () => {
    const s = { state: "waiting", app: "Shop", waited_seconds: 3 } as const;
    expect(waitingFor({ ...s, place: 3 })).toBe("2 others are before you.");
    expect(waitingFor({ ...s, place: 1 })).toBe("You are next in line.");
    expect(waitingFor({ ...s, place: 2, builds_before: 4 })).toBe("4 others are before you.");
    expect(waitingFor({ ...s, place: 3, builds_before: 2 }), "the two before him are in both numbers").toBe("2 others are before you.");
    expect(waitingFor({ ...s, place: 2, builds_before: 0 })).toBe("1 other is before you.");
    const turn = { ...s, place: 1, machine: true };
    expect(waitingFor({ ...turn, builds_before: 3 })).toBe("3 others are before you.");
    expect(waitingFor({ ...turn, builds_before: 1 })).toBe("1 other is before you.");
    expect(waitingFor({ ...turn, builds_before: 0 })).toBe("It is your turn. We are waiting for a free machine.");
    expect(waitingFor({ ...turn, builds_before: 2, none_can: true }), "it is no line").toBe("No connected computer can run this right now. It starts by itself when one is there.");
    expect(waitingFor({ ...turn, none_can: true, could_run: "a Mac with macOS 26 or newer" })).toBe(
      "No connected computer can run this right now. A Mac with macOS 26 or newer can. It starts by itself when one is there.",
    );
    expect(waitingFor(turn), "nobody knows whether it is his turn").toBe("We are waiting for a free machine.");
    const starting = { ...s, state: "starting" } as const;
    expect(waitingFor(starting)).toBe("A fresh machine is being prepared for you.");
    expect(waitingFor(starting, "booting")).toBe("The simulated iPhone is starting up.");
    expect(waitingFor({ ...starting, platform: "android" }, "booting")).toBe("The simulated Android phone is starting up.");
    expect(waitingFor({ ...starting, platform: "watch" }, "booting"), "an unknown word is no iPhone").toBe("The simulated phone is starting up.");
    expect(waitingFor(starting, "installing")).toBe("The app is being installed.");
    expect(waitingFor(starting, "launching")).toBe("The app is opening.");
    for (const its of ["running", "app_stopped"]) expect(waitingFor(starting, its)).toBe("The first picture is on its way.");
    expect(waitingFor(starting, "reconnecting")).toMatch(/^The connection to the phone was lost for a moment\./);
    expect([-1, 7, 750, 3593, 3599.6, 3725, 36_000].map(clock)).toEqual(["0:00", "0:07", "12:30", "59:53", "1:00:00", "1:02:05", "10:00:00"]);
  });
});
