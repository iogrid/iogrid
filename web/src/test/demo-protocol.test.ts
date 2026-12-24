/** The page and the contract (docs/contracts/demo-v1), and each word of the servers. */
import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

import { Fingers } from "@/lib/demo/fingers";
import { keyMessage, readMessage, readPicture, textMessages, typed, type ToServer } from "@/lib/demo/protocol";
import { REASONS, REFUSALS, about, clock, typical, waitingFor } from "@/lib/demo/words";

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
const { vectors } = JSON.parse(read("docs/contracts/demo-v1/vectors.json")) as { vectors: Vector[] };
const bytes = (hex: string) => Uint8Array.from(hex.match(/../g)!, (b) => parseInt(b, 16)).buffer;

describe("the contract", () => {
  const passed = vectors.filter((v) => v.from === "device" && v.does === "pass");
  it.each(passed.filter((v) => v.text))("the page reads: $name", ({ text, out }) => {
    expect(readMessage(out ?? text!)).toEqual(JSON.parse(out ?? text!));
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
    { t: "keyframe" }, { t: "text", text: 'Grüße "1" <b> 👋' },
  ];
  it.each(sent)("the relay passes on: %j", (m) => {
    const same = vectors.filter((v) => v.from === "visitor" && v.does === "pass" && !v.out && v.text)
      .map((v) => JSON.parse(v.text!) as unknown);
    expect(same).toContainEqual(m);
  });

  it("the page drops what it does not know", () => {
    for (const raw of ["", "x", "null", "[]", "1", '{"t":"run"}', '{"t":"toString"}', '{"t":"keyboard"}', '{"t":"demo","state":"running"}',
      '{"t":"hello","width":0,"height":1,"codec":"jpeg","device":""}']) {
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
    // A phone puts in another word.
    expect(typed("teh", "the ")).toEqual([del, del, { t: "text", text: "he " }]);
    expect(typed("same", "same")).toEqual([]);
  });

  const key = (k: Partial<KeyboardEvent>) =>
    keyMessage({ key: "a", ctrlKey: false, metaKey: false, isComposing: false, getModifierState: () => false, ...k });
  it("keys", () => {
    expect(key({})).toEqual({ t: "text", text: "a" });
    expect(key({ key: "Backspace" })).toEqual({ t: "key", key: "delete" });
    // The way out for whoever has no mouse.
    expect(key({ key: "Tab" })).toBeNull();
    for (const k of [{ ctrlKey: true }, { metaKey: true }, { isComposing: true }, { key: "Shift" }, { key: "Dead" }, { key: "F5" }]) {
      expect(key(k)).toBeNull();
    }
    expect(key({ key: "@", ctrlKey: true, getModifierState: (m: string) => m === "AltGraph" })).toEqual({ t: "text", text: "@" });
  });
});

describe("fingers", () => {
  const setup = () => {
    const sent: ToServer[] = [];
    const pairs: number[] = [];
    const f = new Fingers(() => new DOMRect(100, 50, 200, 400), (m) => sent.push(m), (p) => pairs.push(p.length));
    return { f, sent, pairs };
  };
  const at = (clientX: number, clientY: number, more = {}) => ({ pointerId: 1, pointerType: "mouse", clientX, clientY, altKey: false, ...more });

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

describe("words", () => {
  const go = read("coordinator/services/build-gateway/internal/demos/demos.go");
  const all = (pattern: RegExp) => [...go.matchAll(pattern)].map((m) => m[1]!);

  it("each reason of an end has its sentence", () => {
    const reasons = all(/\bReason = "([a-z_]+)"/g);
    expect(reasons.length).toBeGreaterThan(8);
    expect(Object.keys(REASONS).sort()).toEqual(reasons.sort());
  });

  it("each refusal that a visitor can get has its sentence", () => {
    const maker = ["no_app", "build_not_ready", "too_many_links", "app_too_large"];
    const others = ["not_found", "over", "lost", "key_spent"]; // they do not answer a start
    const start = all(/&Refusal\{"([a-z_]+)"/g).filter((c) => ![...maker, ...others].includes(c));
    expect(start.length).toBeGreaterThan(7);
    expect(Object.keys(REFUSALS).filter((c) => !["link_incomplete", "offline", "failed"].includes(c)).sort()).toEqual(start.sort());
  });

  it("the state while waiting says only what was measured", () => {
    const s = { state: "waiting", app: "Shop", waited_seconds: 3 } as const;
    expect(waitingFor({ ...s, place: 3 })).toBe("You are number 3 in the line.");
    expect(waitingFor({ ...s, place: 1 })).toBe("You are the next one in the line.");
    expect(waitingFor({ ...s, machine: true })).toBe("It is your turn. We wait for a free Mac.");
    const starting = { ...s, state: "starting" } as const;
    expect(waitingFor(starting)).toBe("A Mac prepares a fresh machine for you.");
    expect(waitingFor(starting, "booting")).toBe("The simulated iPhone starts. That can take a minute.");
    expect(waitingFor(starting, "installing")).toBe("The app is being installed.");
    expect(waitingFor(starting, "launching")).toMatch(/^The app opens\. .*two minutes/);
    expect(waitingFor(starting, "running")).toBe("The first picture is on its way.");
    expect(typical(s)).toMatch(/not measured/);
    expect(typical({ ...s, typical_start_seconds: 250, typical_of_starts: 1 })).toMatch(/last start took about 4 minutes/);
    expect(typical({ ...s, typical_start_seconds: 44, typical_of_starts: 20 })).toMatch(/last 20 starts took about 40 seconds/);
    expect([clock(7), clock(750), clock(-1), about(4)]).toEqual(["0:07", "12:30", "0:00", "about 10 seconds"]);
  });
});
