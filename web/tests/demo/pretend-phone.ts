/**
 * Stands in for the relay and the device where a test is about what the visitor sees: a
 * small app in a second page of the browser. Each finger of the visitor is a finger there,
 * and he gets a picture of it after each change. It speaks what the page needs to know of
 * docs/contracts/demo-v1, always through the relay.
 */
import { setTimeout as sleep } from "node:timers/promises";

import type { Browser, BrowserContext, CDPSession, Page, WebSocketRoute } from "@playwright/test";

import type { DemoState, FromServer, ToServer } from "../../src/lib/demo/protocol";
import { POINTS, type PhoneSize } from "../../src/lib/phone-size";

/** As the two devices are: the picture is so large, and the app sees half of it. */
const DEVICES = {
  ios: { width: 400, height: 872, device: "iPhone 17" },
  android: { width: 360, height: 640, device: "Android phone" },
} as const;

const HEAD = "rgb(20, 60, 92)";
/** The colours at the upper and the lower edge of the picture. */
export const EDGES = { ios: [HEAD, "rgb(248, 246, 241)"], android: [HEAD, "rgb(0, 0, 0)"] } as const;

/** A shop: a list that can be moved, a page for each thing, and a field with a keyboard that is part of the picture. */
const app = (android: boolean) => `<!doctype html><meta name="viewport" content="width=device-width">
<style>
  * { box-sizing: border-box; margin: 0; -webkit-tap-highlight-color: transparent }
  html, body { height: 100%; overflow: hidden; font: 16px/1.4 system-ui, sans-serif; color: #1d2733; background: #f8f6f1 }
  body { display: flex; flex-direction: column }
  header { background: ${HEAD}; color: #fff; padding: ${android ? "6px 16px 14px" : "14px 20px 16px"} }
  .bar { display: flex; justify-content: space-between; font: 600 ${android ? 12 : 15}px system-ui; margin-bottom: ${android ? 10 : 22}px }
  h1 { font-size: 26px } #field { margin-top: 12px; background: #fff; color: #5a6675; border-radius: 12px; padding: 11px 14px; height: 44px }
  main { flex: 1; min-height: 0; overflow-y: auto; scrollbar-width: none; padding: 14px 16px; touch-action: pan-y }
  .thing { display: flex; gap: 14px; align-items: center; background: #fff; border-radius: 16px; padding: 12px; margin-bottom: 12px; box-shadow: 0 1px 3px #0002 }
  .thing i { width: 62px; height: 62px; border-radius: 12px } .thing b { display: block }
  #keys { display: none; background: #d3d6dc; padding: 8px 4px 26px } .typing #keys { display: block }
  #keys div { display: flex; justify-content: center; gap: 5px; margin-bottom: 9px }
  #keys span { flex: 1; max-width: 36px; height: 40px; border-radius: 6px; background: #fff; display: grid; place-items: center }
  footer { background: ${android ? "#000" : "transparent"}; height: ${android ? 48 : 26}px; display: flex; justify-content: space-around; align-items: center; color: #fff }
  #home { display: none; position: fixed; inset: 0; background: linear-gradient(#274060, #7a5c6e); padding: 72px 22px; grid-template-columns: repeat(4, 1fr); gap: 22px 14px; align-content: start }
  .at-home #home { display: grid } #home div { color: #fff; font-size: 12px; text-align: center; white-space: nowrap }
  #home i { display: grid; place-items: center; width: 58px; height: 58px; margin: 0 auto 6px; border-radius: 14px; font: 700 26px system-ui }
  footer u { width: 140px; height: 5px; border-radius: 3px; background: #111 }
</style>
<header><div class="bar"><span>9:41</span><span>${android ? "&#9650; 87%" : "5G &nbsp;87%"}</span></div><h1>Corner shop</h1><div id="field">Search</div></header>
<main></main><div id="keys"></div><div id="home"></div>
<footer>${android ? "<span id=back>&#9664;</span><span>&#9679;</span><span>&#9632;</span>" : "<u></u>"}</footer>
<script>
  const main = document.querySelector("main"), field = document.getElementById("field"), keys = document.getElementById("keys");
  const things = [["Coffee beans", "#7a4a2b"], ["Olive oil", "#8c9a2e"], ["Sea salt", "#7fa8bd"], ["Dark chocolate", "#4b2b2b"], ["Honey", "#d99a1c"], ["Green tea", "#4f8a5b"], ["Red pepper", "#b5402f"], ["Dates", "#8a5a3a"], ["Almonds", "#c49a6c"], ["Rice", "#b9b39f"]];
  main.innerHTML = things.map(([name, c], i) => '<div class="thing"><i style="background:' + c + '"></i><div><b>' + name + "</b>" + (3 + i) + ".50</div></div>").join("");
  keys.innerHTML = ["qwertyuiop", "asdfghjkl", "zxcvbnm"].map((r) => "<div>" + [...r].map((k) => "<span>" + k + "</span>").join("") + "</div>").join("");
  field.onclick = () => { document.body.classList.add("typing"); field.textContent = "" };
  keys.onclick = (e) => { if (e.target.tagName === "SPAN") field.textContent += e.target.textContent };
  main.onclick = () => document.body.classList.remove("typing");
  function begins(names) {
    const colours = ["#1f6f5c", "#b5402f", "#d99a1c", "#5a4fa3"];
    document.getElementById("home").innerHTML = names.map((n, i) => '<div><i style="background:' + colours[i % 4] + '">' + n[0] + "</i>" + n + "</div>").join("");
    document.querySelectorAll("#home div").forEach((d, i) => { d.onclick = () => { document.querySelector("h1").textContent = names[i]; document.body.classList.remove("at-home") } });
    document.body.classList.add("at-home");
  }
</script>`;

type Platform = keyof typeof DEVICES;
type Said = ToServer & { at: number };

export class PretendPhone {
  /** What the visitor has said, and when it was here (ms of this process). */
  readonly said: Said[] = [];
  /** What happens before the app is there: after so many ms, this. */
  steps: [number, FromServer][] = [];
  now: DemoState;
  /** An app for upright phones only stays as it is. */
  turns = true;
  /** There is no network between the two, and nobody tells them. */
  quiet = false;

  /** Those of a whole phone. A locked one has none. */
  buttons?: string[];

  private socket?: WebSocketRoute;
  private readonly fingers = new Map<number, { x: number; y: number; id: number }>();
  private wide = false;
  private pictures = 0;
  /** Until then the app may still move. */
  private moves = 0;
  private over = false;

  private constructor(
    readonly platform: Platform,
    private readonly points: { width: number; height: number },
    private readonly context: BrowserContext,
    private readonly page: Page,
    private readonly cdp: CDPSession,
  ) {
    this.now = { state: "starting", app: "Corner shop", platform, waited_seconds: 1, start_up_to_seconds: 240 };
  }

  /** Without a size it is a small Android, or a normal iPhone. */
  static async start(browser: Browser, platform: Platform, size?: PhoneSize): Promise<PretendPhone> {
    const { width, height } = size ? { width: POINTS[platform][size][0], height: POINTS[platform][size][1] } : DEVICES[platform];
    const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 2, hasTouch: true });
    const page = await context.newPage();
    await page.setContent(app(platform === "android"));
    const phone = new PretendPhone(platform, { width, height }, context, page, await context.newCDPSession(page));
    void phone.film();
    return phone;
  }

  async stop(): Promise<void> {
    this.over = true;
    await this.context.close();
  }

  /** It is the phone of its owner, with these apps on its home screen. */
  async whole(apps: string[]): Promise<void> {
    this.buttons = this.platform === "android" ? ["back", "home"] : ["home"];
    await this.page.evaluate((names) => (globalThis as unknown as { begins(n: string[]): void }).begins(names), apps);
  }

  get size() {
    const { width, height } = this.points;
    return this.wide ? { width: height * 2, height: width * 2 } : { width: width * 2, height: height * 2 };
  }

  tell(m: FromServer): void {
    if (m.t === "demo") this.now = m;
    if (!this.quiet) this.socket?.send(JSON.stringify(m));
  }

  /** The visitor connects. */
  meet(socket: WebSocketRoute): void {
    if (this.quiet) return void socket.close({ code: 1012 });
    this.socket = socket;
    socket.onMessage((raw) => void (this.quiet || this.hears(JSON.parse(String(raw)) as ToServer)));
    socket.onClose(() => {
      if (this.socket === socket) this.socket = undefined;
      void socket.close();
    });
  }

  private async hears(m: ToServer): Promise<void> {
    if (m.t === "line") return this.tell(m);
    this.said.push({ ...m, at: performance.timeOrigin + performance.now() });
    if (m.t === "view") {
      this.tell({ ...this.now, t: "demo" });
      const since = Date.now();
      for (const [ms, step] of this.steps) {
        await sleep(Math.max(since + ms - Date.now(), 0));
        this.tell(step);
      }
      this.steps = [];
      this.tell({ ...this.now, t: "demo", state: "running" });
      this.greet();
      this.tell({ t: "state", state: "running" });
    } else if (m.t === "touch") await this.touched(m);
    else if (m.t === "button" && m.name === "home") {
      await this.page.evaluate(() => document.body.classList.add("at-home"));
      this.moves = Date.now() + 500;
    }
    else if (m.t === "link") this.tell({ t: "link", id: m.id, is: "opened" });
    else if (m.t === "rotate" && this.turns) await this.turn(m.to === "landscape");
  }

  /** Its picture is turned: because the visitor has turned the phone, or by the app itself. */
  async turn(wide: boolean): Promise<void> {
    this.wide = wide;
    const { width, height } = this.size;
    await this.page.setViewportSize({ width: width / 2, height: height / 2 });
    this.greet();
  }

  private greet(): void {
    this.tell({ t: "hello", ...this.size, scale: 2, codec: "jpeg", device: DEVICES[this.platform].device, platform: this.platform, ...(this.buttons && { buttons: this.buttons, browser: true }) });
    this.moves = Date.now() + 500;
  }

  private async touched({ phase, x, y, id }: Extract<ToServer, { t: "touch" }>): Promise<void> {
    const { width, height } = this.size;
    if (phase === "up") this.fingers.delete(id);
    else this.fingers.set(id, { x: (x * width) / 2, y: (y * height) / 2, id });
    const type = phase === "down" ? "touchStart" : phase === "move" ? "touchMove" : "touchEnd";
    await this.cdp.send("Input.dispatchTouchEvent", { type, touchPoints: [...this.fingers.values()] }).catch(() => {});
    this.moves = Date.now() + 500;
  }

  private async film(): Promise<void> {
    while (!this.over) {
      if (Date.now() > this.moves || !this.socket) {
        await sleep(10);
        continue;
      }
      const data = await this.page.screenshot({ type: "jpeg", quality: 85 }).catch(() => undefined);
      if (!data) continue;
      const head = Buffer.alloc(16);
      head[0] = 2;
      head[1] = 1;
      head.writeUInt32BE(this.pictures++, 4);
      head.writeBigUInt64BE(BigInt(Math.round(performance.now() * 1000)), 8);
      if (!this.quiet) this.socket?.send(Buffer.concat([head, data]));
    }
  }
}
