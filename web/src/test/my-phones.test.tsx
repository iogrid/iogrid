/** The pages with the phones of a workspace, with a made-up service. web/tests has the real one, in a browser. */
import { readFileSync } from "node:fs";
import path from "node:path";

import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { MyPhones } from "@/components/phones/my-phones";
import { NewPhone } from "@/components/phones/new-phone";
import { OnePhone } from "@/components/phones/one-phone";
import { Said } from "@/design";
import { ApiError } from "@/lib/api";
import { takeWish } from "@/lib/pay-and-open";
import { noLonger, ownerOf, saved, stopped, together, usedSoFar, warnsOf, when, why, type Phone, type PhoneApp, type PhoneCost, type Phones } from "@/lib/phones";

import { settles } from "./settles";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const [ONE, TWO] = ["a".repeat(32), "b".repeat(32)];
const PLACE = "/api/v1/customer/phones";
const GRID = 1_000_000_000n;
const grid = (n: number) => String((BigInt(Math.round(n * 10)) * GRID) / 10n);

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }), NOT_YOURS: "" }));
const router = { push: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router, usePathname: () => "/phones" }));
const wallet = { macs: [] as object[], again: vi.fn() };
vi.mock("@/lib/wallet", () => ({ useWallet: () => wallet }));
/** The frame around these pages has the place for what they say. */
const render = (page: React.ReactNode) => draw(<Said>{page}</Said>);

const TOPUP = "7".repeat(8) + "-7777-4777-8777-" + "7".repeat(12);
const SHOP_OPEN = { sells: true, broken: false, unit: "1000000000", unit_price: 8, currency: "USD", unit_minutes: 1, min_units: 10, max_units: 1000, label: "", test: true, topups: [] };
/** What is sold to this workspace. Undefined: he may not buy. */
let shop: typeof SHOP_OPEN | undefined;
const assigned = vi.fn();

const phone = (part: Partial<Phone> = {}): Phone => ({ id: ONE, name: "Shop", app: "Shop", platform: "android", stays: true, state: "paused", ...part });
const running = { number: 1, state: "running" as const, app: "Shop", waited_seconds: 1 };
const money = (balance: number, available = balance) => ({
  balance: grid(balance),
  available: grid(available),
  frozen: false,
  prices_per_minute: { ios: grid(0.5), android: grid(0.5) },
});

/** A phone that was not open today. */
const COST: PhoneCost = {
  price_per_minute: grid(0.5),
  low_price_per_minute: "10000000",
  first_minutes: 20,
  first_minutes_left: 20,
  minutes: 9_020,
  storage_per_day: "0",
  storage_gb: 0,
  gb_day: grid(0.1),
};

let all: Phones;
let apps: PhoneApp[];
/** The next answer to this call is a no. */
let refused: Record<string, [number, string]>;
type Asked = { method: string; path: string; body?: Record<string, unknown> };
let asked: Asked[];

const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname: path, searchParams } = new URL(url, "http://localhost");
  const method = init.method ?? "GET";
  const body = init.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : undefined;
  asked.push({ method, path, body });
  expect(body?.workspace_id ?? searchParams.get("workspace_id"), "each call says for which workspace").toBe(WORKSPACE);
  const call = `${method} ${path.replace(PLACE, "").replace("/api/v1/customer/billing", "") || "/"}`;
  const no = refused[call];
  if (no) {
    delete refused[call];
    return Response.json({ error: no[1], message: "in words for a developer" }, { status: no[0] });
  }
  const [, id, step] = path.replace(PLACE, "").split("/");
  const about = all.phones.find((p) => p.id === id);
  // What he shows to others is in show-an-app.test.tsx.
  if (path === "/api/v1/customer/links") return Response.json({ links: [], counted_days: 90 });
  switch (call.replace(ONE, "{id}").replace(TWO, "{id}")) {
    case "GET /":
      return Response.json(all);
    case "GET /topups":
      return shop ? Response.json(shop) : Response.json({ error: "owner_or_admin_only", message: "" }, { status: 403 });
    case "POST /topups":
      return Response.json({ id: TOPUP, pay_at: "https://pay.example/1", state: "waiting" }, { status: 201 });
    case "GET /apps":
      return Response.json({ apps, most_bytes: 250 << 20 });
    case "POST /apps":
      return Response.json({ url: "https://build.example/v1/phones/apps/1", permit: "a.permit" }, { status: 201 });
    case "POST /": {
      const made = phone({ id: TWO, name: (body!.name as string) || "Shop", stays: !body!.temporary });
      all.phones.push(made);
      return Response.json(made, { status: 201 });
    }
    case "PATCH /{id}":
      Object.assign(about!, body);
      return Response.json(about);
    case "POST /{id}/apps": {
      const app = { id: "f".repeat(32), app: "Cinema", build_id: body!.build_id as string, artifact: body!.artifact as string, waits: about!.state === "running" };
      about!.apps = [...about!.apps!, app];
      return Response.json(about);
    }
    case "DELETE /{id}":
      Object.assign(about!, { state: "deleted", gone_at: "2027-01-02T10:00:00Z" });
      return new Response(null, { status: 204 });
    default:
      if (step === "apps") about!.apps = about!.apps!.filter((a) => a.id !== path.split("/").at(-1));
      if (step === "pause") Object.assign(about!, { state: "paused", opening: undefined });
      if (step === "bring-back") Object.assign(about!, { state: "paused", gone_at: undefined });
      return step === "pause" ? new Response(null, { status: 204 }) : Response.json(about);
  }
});

class Upload {
  static all: Upload[] = [];
  method = "";
  url = "";
  headers: Record<string, string> = {};
  sent?: File;
  aborted = false;
  status = 0;
  response: unknown = null;
  upload: { onprogress?: (e: object) => void } = {};
  onload?: () => void;
  onerror?: () => void;
  onabort?: () => void;
  constructor() {
    Upload.all.push(this);
  }
  open(method: string, url: string) {
    Object.assign(this, { method, url });
  }
  setRequestHeader(name: string, value: string) {
    this.headers[name] = value;
  }
  send(file: File) {
    this.sent = file;
  }
  abort() {
    this.aborted = true;
    this.onabort?.();
  }
  at(share: number) {
    return act(async () => this.upload.onprogress?.({ lengthComputable: true, loaded: share * 1000, total: 1000 }));
  }
  answers(status: number, response: unknown) {
    return act(async () => {
      Object.assign(this, { status, response });
      this.onload!();
    });
  }
}

const button = (name: string | RegExp, within_: HTMLElement = document.body) => within(within_).getByRole("button", { name });
/** The second press of a double one, or any other that comes before he can have read what stands there. */
const tooSoon = (name: string | RegExp, within_?: HTMLElement) => act(async () => void fireEvent.click(button(name, within_)));
const press = async (name: string | RegExp, within_?: HTMLElement) => {
  await settles(button(name, within_));
  await tooSoon(name, within_);
};
const calls = (method: string) => asked.filter((a) => a.method === method).map(({ path, body }) => [path.replace(PLACE, ""), body]);
const card = (name = "Shop") => screen.getByRole("article", { name });
const file = new File(["an app"], "Shop.apk");
const choose = (f = file) => act(async () => void fireEvent.change(screen.getByLabelText("File with the app"), { target: { files: [f] } }));
const upload = async () => {
  await waitFor(() => expect(Upload.all.at(-1)?.sent).toBeDefined());
  return Upload.all.at(-1)!;
};
const SENT = { build_id: "c".repeat(32), artifact: "Shop.apk", app: "Shop", platform: "android" };

/** It is noon when a test begins, and time goes on from there. So no minute and no day turns on the way, however busy the machine is. */
const NOW = new Date(2026, 11, 28, 12).getTime();

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: NOW });
  all = { phones: [phone()], platforms: ["android"], credit: money(100) };
  apps = [];
  refused = {};
  asked = [];
  Upload.all = [];
  shop = undefined;
  wallet.macs = [];
  sessionStorage.clear();
  localStorage.clear();
  for (const f of [router.push, router.replace, assigned]) f.mockReset();
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("location", { pathname: "/phones", search: "", assign: assigned, replace: assigned, origin: "http://localhost", href: "http://localhost/phones" });
  vi.stubGlobal("XMLHttpRequest", Upload);
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const OPEN = "Open it";
/** The page about a phone lays its list of apps out in rows. */
const [SHOP, NOTES] = [
  { id: "1".repeat(32), app: "Shop", build_id: "8".repeat(32), artifact: "Shop.apk" },
  { id: "2".repeat(32), app: "Notes", build_id: "9".repeat(32), artifact: "Notes.apk" },
] as const;

/** What a service says that has a choice of sizes. */
const ALL = ["small", "normal", "large", "tablet"];
const SIZES = { android: ALL, ios: ALL } as Phones["sizes"];
/** And one from before an iPhone had it. */
const ANDROID_ONLY = { android: ALL } as Phones["sizes"];

describe("how large it is", () => {
  const taken = () => screen.getAllByRole("radio").filter((r) => (r as HTMLInputElement).checked && r.closest(".sizes")).map((r) => (r as HTMLInputElement).value);

  it("is chosen where a phone is made: normal, until somebody takes another one", async () => {
    all = { ...all, sizes: SIZES, without_app: ["android"], whole: ["android"], keeps_data: ["android"] };
    render(<NewPhone />);
    const choice = within(await screen.findByRole("group", { name: "How large?" }));
    expect(choice.getAllByRole("radio").map((r) => r.closest("label")!.textContent)).toEqual(["Small", "Normal", "Large", "Tablet"]);
    expect(taken()).toEqual(["normal"]);
    fireEvent.click(choice.getByRole("radio", { name: "Tablet" }));
    expect(choice.getByText("As tablets of about 10 inches are.")).toBeVisible();
    await press(OPEN);
    await waitFor(() => expect(calls("POST")[0]).toEqual(["", { workspace_id: WORKSPACE, platform: "android", name: "", temporary: false, size: "tablet" }]));
  });

  it("is chosen for an iPhone with the same words, drawn as iPhones, and its tablet is an iPad", async () => {
    all = { ...all, platforms: ["android", "ios"], sizes: SIZES, without_app: ["android", "ios"], whole: ["android", "ios"] };
    render(<NewPhone />);
    fireEvent.click(await screen.findByRole("radio", { name: /iPhone/ }));
    const choice = within(await screen.findByRole("group", { name: "How large?" }));
    expect(choice.getAllByRole("radio").map((r) => r.closest("label")!.textContent)).toEqual(["Small", "Normal", "Large", "Tablet"]);
    expect([...document.querySelectorAll(".size .ph")].map((p) => p.className)).toEqual(ALL.map((size) => `ph i-${size}`));
    expect(taken()).toEqual(["normal"]);
    fireEvent.click(choice.getByRole("radio", { name: "Tablet" }));
    expect(choice.getByText("An iPad of 11 inches.")).toBeVisible();
    await press(OPEN);
    await waitFor(() => expect(calls("POST")[0]).toEqual(["", { workspace_id: WORKSPACE, platform: "ios", name: "", temporary: false, size: "tablet" }]));
  });

  it("is no question where there is none: at a service that has no sizes of an iPhone, or none at all", async () => {
    all = { ...all, platforms: ["android", "ios"], sizes: ANDROID_ONLY, without_app: ["android", "ios"] };
    render(<NewPhone />);
    fireEvent.click(await screen.findByRole("radio", { name: /iPhone/ }));
    expect(screen.queryByRole("group", { name: "How large?" })).toBeNull();
    await press(OPEN);
    await waitFor(() => expect(calls("POST")[0]![1]).not.toHaveProperty("size"));
    cleanup();
    all = { ...all, sizes: undefined };
    render(<NewPhone />);
    await screen.findByRole("radio", { name: /Android/ });
    expect(screen.queryByRole("group", { name: "How large?" })).toBeNull();
  });

  it("can be changed later, from the next opening on", async () => {
    all = { ...all, sizes: SIZES, phones: [phone({ size: "small", state: "running", opening: { ...running, size: "small" } })] };
    render(<OnePhone id={ONE} />);
    await screen.findByRole("button", { name: "Change its size" });
    await press("Change its size");
    expect(taken()).toEqual(["small"]);
    expect(document.activeElement).toHaveAttribute("value", "small");
    expect(screen.getByText(/has the new size the next time you open it. All that is on it stays/)).toBeVisible();
    fireEvent.click(screen.getByRole("radio", { name: "Large" }));
    await press("Save");
    expect(calls("PATCH")).toEqual([[`/${ONE}`, { size: "large" }]]);
    expect(await screen.findByText("Large from the next time you open it. Now it is open as a small phone.")).toBeVisible();
    expect(button("Change its size")).toHaveFocus();
  });

  it("stays as it is when nobody changes it, the same one is taken, or the service says no", async () => {
    all = { ...all, sizes: SIZES, phones: [phone({ size: "normal" })] };
    render(<OnePhone id={ONE} />);
    await screen.findByRole("button", { name: "Change its size" });
    await press("Change its size");
    await press("Save");
    expect(calls("PATCH")).toEqual([]);
    await press("Change its size");
    fireEvent.click(screen.getByRole("radio", { name: "Tablet" }));
    refused[`PATCH /${ONE}`] = [400, "wrong_size"];
    await press("Save");
    expect(await screen.findByRole("alert")).toHaveTextContent("We do not have this size. Take another one.");
    fireEvent.keyDown(screen.getByRole("radio", { name: "Tablet" }), { key: "Escape" });
    expect(screen.getByText("Normal")).toBeVisible();
  });

  it("can be changed for an iPhone, too, and nothing on it goes", async () => {
    all = { ...all, sizes: SIZES, phones: [phone({ platform: "ios", size: "normal", state: "running", opening: { ...running, size: "tablet" } })] };
    render(<OnePhone id={ONE} />);
    expect(await screen.findByText("Normal from the next time you open it. Now it is open as an iPad.")).toBeVisible();
    await press("Change its size");
    expect(taken()).toEqual(["normal"]);
    expect(screen.getByText(/has the new size the next time you open it. All that is on it stays/)).toBeVisible();
    fireEvent.click(screen.getByRole("radio", { name: "Small" }));
    await press("Save");
    expect(calls("PATCH")).toEqual([[`/${ONE}`, { size: "small" }]]);
  });

  it("is not there to change where the service has none for an iPhone", async () => {
    all = { ...all, sizes: ANDROID_ONLY, phones: [phone({ platform: "ios" })] };
    render(<OnePhone id={ONE} />);
    await screen.findByRole("button", { name: "Change its name" });
    expect(screen.queryByRole("button", { name: "Change its size" })).toBeNull();
  });
});

describe("a new phone", () => {
  const show = async () => {
    render(<NewPhone />);
    await screen.findByRole("group", { name: "Which phone?" });
    await act(async () => {});
  };
  const opened = vi.fn();
  beforeEach(() => {
    all.phones = [];
    opened.mockReset().mockReturnValue(null); // no window of its own: then it opens in this tab
    vi.stubGlobal("open", opened);
  });
  const paths = () => calls("POST").filter(([path]) => path !== "/apps");

  it("is an app from his device and one button, and then it opens", async () => {
    await show();
    expect(screen.getByRole("heading", { level: 1, name: "Which phone?" })).toBeVisible();
    expect(screen.getByRole("radio", { name: /Android/ })).toBeChecked();
    expect(screen.getByText("Opens in about 30 seconds")).toBeVisible();
    expect(screen.getByLabelText(/It stays/)).toBeChecked();

    await choose();
    expect(screen.getByText("Shop.apk")).toBeVisible();
    await press(OPEN);
    const x = await upload();
    expect(calls("POST")).toEqual([["/apps", { workspace_id: WORKSPACE, file_name: "Shop.apk", bytes: file.size }]]);
    expect([x.method, x.url, x.headers.Authorization, x.sent]).toEqual(["PUT", "https://build.example/v1/phones/apps/1", "Bearer a.permit", file]);

    await x.at(0.42);
    const bar = screen.getByRole("progressbar", { name: "Your app goes to ioGrid" });
    expect(bar).toHaveAttribute("aria-valuenow", "42");
    expect(screen.getByText(/^42 %, /)).toBeVisible();
    await x.at(1);
    expect(screen.getByText("It is here. We look into it.")).toBeVisible();
    expect(calls("POST")).toHaveLength(1);

    await x.answers(201, SENT);
    expect(paths()).toEqual([["", { workspace_id: WORKSPACE, build_id: SENT.build_id, artifact: "Shop.apk", name: "", temporary: false }]]);
    expect(assigned).toHaveBeenCalledWith(`/phone/${TWO}?workspace=${WORKSPACE}`);
    expect(sessionStorage.getItem("iogrid-phone-begins"), "its page opens it at once").toBe(TWO);
  });

  it.each([
    [422, "app_for_real_iphone", /built for a real iPhone\. Ask your tool/],
    [400, "app_is_bundle", /needs the \.apk/],
    [400, "wrong_file", /ends in \.apk/],
    [422, "app_wrong_processor", /arm64/],
    [500, "internal", "That did not work. Try it once more."],
    [413, "too_much_stored", /7 days later/],
  ])("says why a file is not taken before it is sent: %i %s", async (status, code, sentence) => {
    refused["POST /apps"] = [status, code];
    await show();
    await choose();
    await press(OPEN);
    expect(await screen.findByRole("alert")).toHaveTextContent(sentence);
    expect(Upload.all, "nothing was sent").toHaveLength(0);
    // And he may try again at once: with the same file where it is not the file, and with another one where it is.
    if (screen.queryByRole("button", { name: "Choose another file" })) await choose(new File(["b"], "Other.apk"));
    await press(OPEN);
    expect((await upload()).sent).toBeDefined();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it.each([
    [422, "app_needs_newer_android", /newer Android than 14/],
    [422, "package_unsafe_path", /damaged/],
    [422, "package_damaged", /damaged/],
    [401, "bad_permit", /The connection broke/],
    [507, "store_full", /cannot take files/],
    [502, undefined, "That did not work. Try it once more."],
  ])("says why a file is not taken after it was sent: %i %s", async (status, error, sentence) => {
    await show();
    await choose();
    await press(OPEN);
    await (await upload()).answers(status, error && { error });
    expect(await screen.findByRole("alert")).toHaveTextContent(sentence);
    expect(paths(), "no phone was made").toEqual([]);
    expect(screen.queryByRole("progressbar")).toBeNull();
    expect(assigned).not.toHaveBeenCalled();
  });

  it("says that the connection broke, and stops when he wants it", async () => {
    await show();
    await choose();
    await press(OPEN);
    const first = await upload();
    await act(async () => first.onerror!());
    expect(screen.getByRole("alert")).toHaveTextContent("The connection broke. Send it once more.");
    await press(OPEN);
    await waitFor(() => expect(Upload.all).toHaveLength(2));
    await waitFor(() => expect(Upload.all[1]!.sent).toBeDefined());
    await Upload.all[1]!.at(0.1);
    await press("Stop");
    expect(Upload.all[1]!.aborted).toBe(true);
    expect(screen.queryByRole("alert"), "he knows it himself").toBeNull();
    expect(screen.getByRole("button", { name: OPEN })).toBeEnabled();
  });

  it("does not send a file twice when only the phone could not be made", async () => {
    refused["POST /"] = [409, "too_many_phones"];
    await show();
    await choose();
    await press(OPEN);
    await (await upload()).answers(201, SENT);
    expect(await screen.findByRole("alert")).toHaveTextContent("There is no room for one more. Delete a phone that you do not need.");
    await press(OPEN);
    await waitFor(() => expect(assigned).toHaveBeenCalled());
    expect(Upload.all).toHaveLength(1);
  });

  it("says at once what is too large, empty, or for the other kind, and sends nothing", async () => {
    all.platforms = ["android", "ios"];
    await show();
    const large = new File(["an app"], "Large.apk");
    Object.defineProperty(large, "size", { value: 312 << 20 });
    await choose(large);
    expect(screen.getByRole("alert")).toHaveTextContent("“Large.apk” is too large.It has 312.0 MB, and an app may have 250.0 MB.");
    await choose(new File([], "Shop.apk"));
    expect(screen.getByRole("alert")).toHaveTextContent("“Shop.apk” is empty.Choose another file.");
    await press(OPEN);
    expect(calls("POST")).toEqual([]);

    // The wrong phone for this file: one press changes the phone, and the file stays.
    await choose(new File(["an app"], "Shop.zip"));
    expect(screen.getByRole("alert")).toHaveTextContent("“Shop.zip” is no app for an Android.It goes on an iPhone.");
    await press("Take an iPhone");
    expect(screen.getByRole("radio", { name: /iPhone/ })).toBeChecked();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("Shop.zip")).toBeVisible();
  });

  it.each(["wrong.txt", "Shop", "photo.apk.jpg"])("says at once that %s is no app, and sends nothing", async (name) => {
    await show();
    await choose(new File(["Hello, phone."], name));
    expect(screen.getByRole("alert")).toHaveTextContent(`There is no app for this phone in “${name}”.For an Android it is a file that ends in .apk.`);
    expect(screen.queryByText(/goes on it first/)).toBeNull();
    await press(OPEN);
    expect(calls("POST")).toEqual([]);
    expect(Upload.all).toEqual([]);
  });

  it("says of a file for a real iPhone and one for the Play Store what is needed instead", async () => {
    await show();
    await choose(new File(["x"], "Shop.ipa"));
    expect(screen.getByRole("alert")).toHaveTextContent("Ask your tool to build it “for ioGrid”");
    await choose(new File(["x"], "Shop.aab"));
    expect(screen.getByRole("alert")).toHaveTextContent("A phone here needs the .apk.");
  });

  it.each([
    [["android"], "Until you delete it, with all that you do on it."],
    [[], "Until you delete it. What you do on it is not kept yet."],
  ] as [Phones["keeps_data"], string][])("says what stays, and on whose Mac it is: %j", async (keeps_data, words) => {
    Object.assign(all, { platforms: ["android"], keeps_data });
    await show();
    expect(screen.getByText(words)).toBeInTheDocument();
    expect(screen.getByText(/It runs on somebody’s Mac: use no passwords there that matter elsewhere\./)).toBeVisible();
  });

  it("asks for an app before all else", async () => {
    await show();
    await press(OPEN);
    expect(screen.getByRole("alert")).toHaveTextContent("Put your app on it first.");
    expect(calls("POST")).toEqual([]);
  });

  describe("without an app", () => {
    beforeEach(() => {
      Object.assign(all, { platforms: ["android", "ios"], whole: ["android", "ios"], without_app: ["android", "ios"] });
    });
    const made = (what: object) => [["", { workspace_id: WORKSPACE, name: "", temporary: false, ...what }]];

    it("opens with one press, and an app is an offer", async () => {
      await show();
      expect(screen.getByText(/^Or later\. For an Android it is a file that ends in \.apk\./)).toBeVisible();
      expect(screen.queryByText(/needs one app/)).toBeNull();
      await press(OPEN);
      expect(calls("POST")).toEqual(made({ platform: "android" }));
      expect(screen.queryByRole("alert")).toBeNull();
      expect(sessionStorage.getItem("iogrid-phone-begins")).toContain(TWO);
    });

    it("is an iPhone with one press more, with its name and for one time", async () => {
      await show();
      fireEvent.click(screen.getByRole("radio", { name: /iPhone/ }));
      fireEvent.change(screen.getByLabelText("Its name"), { target: { value: "For Ada" } });
      fireEvent.click(screen.getByLabelText(/For one time/));
      expect(screen.queryByText(/Or later/), "it has no later").toBeNull();
      await press(OPEN);
      expect(calls("POST")).toEqual(made({ platform: "ios", name: "For Ada", temporary: true }));
    });

    it("is what a wrong file leads to", async () => {
      await show();
      await choose(new File(["x"], "photos.aab"));
      expect(screen.getByRole("alert")).toBeVisible();
      await press(OPEN);
      expect(calls("POST"), "the file is still there: nobody has said without").toEqual([]);
      await press("Without an app");
      expect(screen.queryByRole("alert")).toBeNull();
      await press(OPEN);
      expect(calls("POST")).toEqual(made({ platform: "android" }));
    });

    it("can be taken with the other kind of phone in sight", async () => {
      await show();
      await choose(new File(["an app"], "Shop.zip"));
      expect(screen.getByRole("button", { name: "Take an iPhone" })).toBeVisible();
      await press("Without an app");
      expect(screen.getByRole("radio", { name: /Android/ })).toBeChecked();
      await press(OPEN);
      expect(calls("POST")).toEqual(made({ platform: "android" }));
    });

    it("takes the app when there is one", async () => {
      await show();
      await choose();
      await press(OPEN);
      await (await upload()).answers(201, SENT);
      await waitFor(() => expect(calls("POST").at(-1)).toEqual(made({ build_id: SENT.build_id, artifact: SENT.artifact })[0]));
    });

    it("says why it was not made, and is made with the next press", async () => {
      refused["POST /"] = [409, "app_needed"];
      await show();
      await press(OPEN);
      expect(await screen.findByRole("alert")).toHaveTextContent("This phone needs an app for now. Put yours on it first.");
      await press(OPEN);
      await waitFor(() => expect(sessionStorage.getItem("iogrid-phone-begins")).toContain(TWO));
    });

    it("is only for the kinds that the service names", async () => {
      all.without_app = ["ios"];
      await show();
      expect(screen.getByText(/A phone needs one app for now\./)).toBeVisible();
      await press(OPEN);
      expect(screen.getByRole("alert")).toHaveTextContent("Put your app on it first.");
      expect(calls("POST")).toEqual([]);
      fireEvent.click(screen.getByRole("radio", { name: /iPhone/ }));
      expect(screen.queryByRole("alert"), "that was about the other one").toBeNull();
      await press(OPEN);
      expect(calls("POST")).toEqual(made({ platform: "ios" }));
    });
  });

  it("takes an app that is here already, a name, and that it is for one time", async () => {
    apps = [
      { build_id: "d".repeat(32), artifact: "New.apk", platform: "android", git_ref: "main", built_at: "2026-12-25T10:00:00Z" },
      { build_id: "e".repeat(32), artifact: "Old.apk", platform: "android", sent: true, built_at: "2026-12-24T10:00:00Z" },
      { build_id: "f".repeat(32), artifact: "Other.zip", platform: "ios", sent: true, built_at: "2026-12-24T10:00:00Z" },
    ];
    await show();
    await press("Take one that is here already");
    const list = screen.getByRole("list", { name: "Apps that are here" });
    expect(within(list).getAllByRole("listitem").map((o) => o.textContent)).toEqual([expect.stringMatching(/^New.apkBuilt from main on /), expect.stringMatching(/^Old.apkBrought on /)]);
    await press("Take it Old.apk");
    fireEvent.change(screen.getByLabelText("Its name"), { target: { value: "  For Ada " } });
    fireEvent.click(screen.getByLabelText(/For one time/));
    await press(OPEN);
    expect(calls("POST")).toEqual([["", { workspace_id: WORKSPACE, build_id: "e".repeat(32), artifact: "Old.apk", name: "For Ada", temporary: true }]]);
  });

  it("offers what there is for this workspace, and says of the other kind that it is not open", async () => {
    await show();
    expect(screen.getByRole("radio", { name: /iPhone/ })).toBeDisabled();
    expect(screen.getByText("Not open for you yet")).toBeVisible();
    expect(screen.getByText("iPhones are not open for your account yet.")).toBeVisible();
    cleanup();
    all.platforms = ["android", "ios"];
    await show();
    expect(screen.queryByText("iPhones are not open for your account yet.")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /iPhone/ }));
    expect(screen.getByText("Opens in 2 to 3 minutes")).toBeVisible();
    expect(screen.getByText(/For an iPhone it is a \.zip/)).toBeVisible();
    cleanup();
    all.platforms = ["ios"];
    await show();
    expect(screen.getByRole("radio", { name: /iPhone/ })).toBeChecked();
    expect(screen.getByRole("radio", { name: /Android/ })).toBeDisabled();
  });

  it("says what it will cost before he presses, also at the button itself", async () => {
    all.new_phone = { android: COST };
    all.keeps_data = ["android"];
    await show();
    const price = "0.5 GRID a minute for the first 20 minutes of a day, then 0.01. Never more than 24.2 a day. Keeping what is on it costs 0.1 GRID a day for each GB, open or paused.";
    expect(screen.getByRole("button", { name: OPEN })).toHaveAccessibleDescription(price);
    expect(screen.getByText("0.5 a minute, at most 24.2 a day")).toBeVisible();
    expect(screen.getByText(/^You have/)).toHaveTextContent("You have 100 GRID");
    cleanup();
    delete all.new_phone;
    delete all.credit;
    await show();
    expect(screen.queryByText(/a minute|You have/), "what nobody knows is not said").toBeNull();
    expect(screen.getByRole("button", { name: OPEN })).toBeEnabled();
  });

  it("names his own Mac, which costs nothing, only while it can take one", async () => {
    wallet.macs = [{ mac: "m", name: "Mac mini", state: "waits" }];
    await show();
    expect(screen.getByText("If it opens on Mac mini, your own Mac, it costs nothing.")).toBeVisible();
    cleanup();
    wallet.macs = [{ mac: "m", name: "Mac mini", state: "silent" }];
    await show();
    expect(screen.queryByText(/your own Mac/)).toBeNull();
  });

  it("asks for no file when no kind of phone is open", async () => {
    all.platforms = [];
    render(<NewPhone />);
    expect(await screen.findByRole("heading", { name: "New phones are closed for a moment." })).toBeVisible();
    expect(screen.getByText("Try again later.")).toBeVisible();
    expect(screen.queryByLabelText("File with the app")).toBeNull();
  });

  it.each([
    ["android", "It is a whole phone and stays yours until you delete it."],
    [undefined, "It is a phone with this one app, and it stays yours until you delete it."],
  ])("promises a whole phone only where there is one: %s", async (kind, words) => {
    all.whole = kind ? ["android"] : [];
    await show();
    expect(screen.getByText(new RegExp(words))).toBeVisible();
    expect(screen.getByLabelText("Its name")).toHaveAttribute("placeholder", kind ? "My Android phone" : "As the app");
  });

  describe("with no GRID left", () => {
    beforeEach(() => {
      all.credit = money(0);
      all.new_phone = { android: { ...COST, minutes: 0 } };
    });
    it("is made, and opens as soon as he has paid", async () => {
      shop = SHOP_OPEN;
      await show();
      const buy = await screen.findByRole("button", { name: "Buy for 2 dollars and open it" });
      expect(screen.getByText(/2 dollars are 25 GRID: two days with an hour each\./)).toBeVisible();
      await choose();
      await act(async () => void fireEvent.click(buy));
      await (await upload()).answers(201, SENT);
      await waitFor(() => expect(assigned).toHaveBeenCalledWith("https://pay.example/1"));
      const [bought] = asked.filter((a) => a.path.endsWith("/billing/topups") && a.method === "POST");
      expect(bought!.body).toEqual({ id: expect.stringMatching(/^[0-9a-f-]{36}$/), workspace_id: WORKSPACE, units: 25 });
      expect(paths().filter(([p]) => p === "")).toHaveLength(1);
      expect(sessionStorage.getItem("iogrid-phone-begins"), "nothing opens before it is paid").toBeNull();
      const wish = takeWish(TOPUP);
      expect(wish).toMatchObject({ phone: TWO, workspace: WORKSPACE });
      expect(takeWish(TOPUP), "once").toBeUndefined();
    });
    it("keeps the phone when the payment cannot begin, and makes no second one", async () => {
      shop = SHOP_OPEN;
      refused["POST /topups"] = [503, "busy"];
      await show();
      await screen.findByRole("button", { name: "Buy for 2 dollars and open it" });
      await choose();
      await press("Buy for 2 dollars and open it");
      await (await upload()).answers(201, SENT);
      expect(await screen.findByText(/is made\. You could not pay yet: Too much is going on/)).toBeVisible();
      await press("Buy for 2 dollars and open it");
      await waitFor(() => expect(assigned).toHaveBeenCalledWith("https://pay.example/1"));
      expect(paths().filter(([p]) => p === "")).toHaveLength(1);
      const orders = asked.filter((a) => a.path.endsWith("/billing/topups") && a.method === "POST").map((a) => a.body!.id);
      expect(new Set(orders).size, "one more try is the same purchase").toBe(1);
    });
    it("promises no price where nothing is sold to him, and only makes the phone", async () => {
      await show();
      expect(screen.queryByRole("button", { name: /Buy/ })).toBeNull();
      expect(screen.getByText("You have no GRID to open it. It is made, and you open it when you have some.")).toBeVisible();
      await choose();
      await press("Make it");
      await (await upload()).answers(201, SENT);
      await waitFor(() => expect(router.push).toHaveBeenCalledWith(`/phones?workspace=${WORKSPACE}`));
      expect(assigned).not.toHaveBeenCalled();
    });
    it("does not sell him what he has: they are held for something else", async () => {
      all.credit = money(5, 0);
      await show();
      expect(screen.getByText("Your GRID are held for what is open now. It opens as soon as they are free.")).toBeVisible();
    });
  });
});

describe("my phones", () => {
  const says = (name = "Shop") => card(name).querySelector(".s")!.textContent;
  const show = async () => {
    render(<MyPhones />);
    await waitFor(() => expect(screen.queryByText("One moment, we look for them.")).toBeNull());
    await act(async () => {});
  };

  it("leads to a new one when there is none", async () => {
    all.phones = [];
    await show();
    expect(router.replace).toHaveBeenCalledWith(`/phones/new?workspace=${WORKSPACE}`);
  });

  it.each<[Partial<Phone>, string]>([
    [{}, "Not opened yet"],
    [{ last: { at: "2025-12-26T12:00:00Z", reason: "ended_by_visitor" } }, `Paused ${new Date("2025-12-26T12:00:00Z").toLocaleDateString(undefined, { day: "numeric", month: "short" })}`],
    [{ last: { at: new Date(NOW).toISOString(), reason: "start_failed" } }, "Did not open the last time"],
    [{ last: { at: new Date(NOW).toISOString(), reason: "moving" } }, "Paused, its Mac had to go"],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "device_lost" } }, "Its Mac went away"],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "no_credit" } }, "Is being saved"],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "paused", away: true } }, "Its Mac went away"],
    [{ state: "running", opening: { ...running, state: "waiting" } }, "Waits for a Mac"],
    [{ state: "running", opening: { ...running, state: "waiting", none_can: true, platform: "ios" } }, "No connected Mac can open it right now"],
    [{ state: "running", opening: { ...running, state: "starting" } }, "Is opening"],
    [{ state: "running", opening: { ...running, picture_at: new Date(NOW - 11.5 * 60_000).toISOString() } }, "Open, 12 minutes so far"],
  ])("say how each is: %j", async (part, words) => {
    all.phones = [phone(part)];
    await show();
    expect(says()).toBe(words);
  });

  it.each<[string, Phones["credit"], RegExp]>([
    ["none", money(0), /used up/],
    ["less than a minute", money(0.3), /used up/],
    ["bought again", money(50), /^Paused /],
  ])("say that the GRID are used up only as long as they are: %s", async (_, credit, words) => {
    all.phones = [phone({ last: { at: "2026-12-26T00:00:00Z", reason: "no_credit" } })];
    all.credit = credit;
    await show();
    expect(says()).toMatch(words);
  });

  it("open in a window of their own, which starts them at once", async () => {
    const stored = new Map<string, string>();
    const own = {
      closed: false,
      opener: window as unknown,
      location: { pathname: "blank", replace: vi.fn() },
      sessionStorage: { setItem: (k: string, v: string) => void stored.set(k, v) },
      focus: vi.fn(),
    };
    const opened = vi.fn((..._: unknown[]) => own);
    vi.stubGlobal("open", opened);
    await show();
    await press("Open Shop");
    expect(opened.mock.calls[0]!.slice(0, 2)).toEqual(["", `iogrid-phone-${ONE}`]);
    expect(own.opener).toBeNull();
    expect(own.location.replace).toHaveBeenCalledWith(`/phone/${ONE}?workspace=${WORKSPACE}`);
    expect([...stored]).toEqual([["iogrid-phone-begins", ONE]]);
    expect(calls("POST"), "the window does it").toEqual([]);

    // It is there already: it is not loaded a second time, only shown.
    cleanup();
    stored.clear();
    own.location.replace.mockClear();
    own.location.pathname = `/phone/${ONE}`;
    all.phones = [phone({ state: "running", opening: running })];
    await show();
    await press("Go in Shop");
    expect(own.location.replace).not.toHaveBeenCalled();
    expect(own.focus).toHaveBeenCalledTimes(2);
    expect(stored.size).toBe(0);

    // The window is there, and the phone has ended in it meanwhile.
    cleanup();
    all.phones = [phone()];
    await show();
    await press("Open Shop");
    expect(own.location.replace).toHaveBeenCalledOnce();
  });

  it("never cost by a press on their picture: that leads to the page about them", async () => {
    all.phones = [phone(), phone({ id: TWO, name: "Other", state: "running", opening: running })];
    const opened = vi.fn(() => null);
    vi.stubGlobal("open", opened);
    await show();
    const picture = (name: string) => card(name).querySelector("a.pic")!;
    expect(picture("Shop")).toHaveAttribute("href", `/phones/${ONE}?workspace=${WORKSPACE}`);
    await act(async () => void fireEvent.click(picture("Shop")));
    expect(opened).not.toHaveBeenCalled();
    // An open one costs already: there the picture leads in.
    await act(async () => void fireEvent.click(picture("Other")));
    expect(opened).toHaveBeenCalled();
    expect(assigned).toHaveBeenCalledWith(`/phone/${TWO}?workspace=${WORKSPACE}`);
  });

  it("can be opened while they are being saved, and without a known price", async () => {
    all.phones = [phone({ state: "saving" })];
    all.credit = undefined;
    await show();
    expect(screen.getByRole("button", { name: "Open Shop" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Pause Shop" })).toBeNull();
  });

  it("are paused at once, and the page says so", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("My phone is open.");
    await press("Pause Shop");
    expect(calls("POST")).toEqual([[`/${ONE}/pause`, undefined]]);
    expect(await screen.findByText("Shop is paused."), "nobody knows yet whether all of it was saved").toBeVisible();
    await waitFor(() => expect(screen.queryByRole("button", { name: "Pause Shop" })).toBeNull());
    expect(localStorage.getItem("iogrid-phone-pauses")).toBe(ONE); // for the window that shows it
  });

  describe("that are paused say what he has to know before he works on", () => {
    const data = { version: 7, saved_at: new Date(NOW - 86_400_000).toISOString() };
    const until = new Date(NOW + 29 * 86_400_000).toLocaleDateString(undefined, { day: "numeric", month: "long" });
    const costs = { ...COST, minutes: 0, storage_per_day: grid(0.1), storage_gb: 1 };
    it.each<[string, Partial<Phone>, string | undefined]>([
      ["what he did last could not be saved", { data, trouble: "too_large" }, "What you did on it last is lost."],
      ["nothing could be saved", { trouble: "cut_off" }, "What you did on it is lost."],
      ["it did not start with what was saved", { data, trouble: "unreadable" }, "It does not start with what was saved last."],
      ["nothing is lost", { data, trouble: "other_system" }, undefined],
      ["all is well", { data }, undefined],
      ["nobody pays for what is kept", { data, storage_unpaid_since: data.saved_at, cost: costs }, `You have too few GRID to keep what is on it: it stays at least until ${until}.`],
      ["it is open", { data, trouble: "too_large", state: "running", opening: running }, undefined],
      ["it is for one time", { trouble: "too_large", stays: false }, undefined],
    ])("%s", async (_, part, says) => {
      all.credit = money(0);
      const one = phone({ keeps_data: true, last: { at: data.saved_at, reason: "paused" }, ...part });
      all.phones = [one];
      await show();
      expect(warnsOf(one, all.credit)).toBe(says);
      if (says) expect(card()).toHaveTextContent(says);
      else expect(card()).not.toHaveTextContent(/lost|too few/);
      cleanup();
      all.phones = [one, ...["c", "d", "e", "f", "0"].map((c) => phone({ id: c.repeat(32), name: `Other ${c}` }))];
      await show(); // many of them, as rows
      const row = within(document.querySelector<HTMLElement>(".plist")!).getByRole("link", { name: "Shop" }).closest("li")!;
      if (says) expect(row).toHaveTextContent(says);
      else expect(row).not.toHaveTextContent(/lost|too few/);
    });
  });

  it("are not opened again by a second press on Pause", async () => {
    all.phones = [phone({ state: "running", opening: running }), phone({ id: TWO, name: "Other" })];
    await show();
    await press("Pause Shop");
    await waitFor(() => expect(screen.queryByRole("button", { name: "Pause Shop" })).toBeNull());
    await tooSoon("Open Other"); // they have changed their places
    await tooSoon("Open Shop");
    expect(assigned).not.toHaveBeenCalled();
    await press("Open Shop");
    expect(assigned).toHaveBeenCalledTimes(1);
  });

  it("say why one was not paused", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    refused[`POST /${ONE}/pause`] = [503, "busy"];
    await show();
    await press("Pause Shop");
    expect(await screen.findByText(/^Shop is not paused\. Too much is going on/)).toBeVisible();
    expect(says()).toBe("Open");
  });

  it("ask before one for one time is closed, and say that it is gone", async () => {
    all.phones = [phone({ stays: false, state: "running", opening: running })];
    await show();
    await press("Pause Shop");
    expect(calls("POST")).toEqual([]);
    const asks = screen.getByRole("dialog", { name: "Pause Shop?" });
    expect(asks).toHaveTextContent("It was made for one time, so it goes for good. Its app is still here.");
    // He has pressed twice, and has not read the question: that is no answer, wherever the second press lands.
    await tooSoon("Pause it");
    await tooSoon("Keep it open");
    await act(async () => void fireEvent.click(asks));
    expect(calls("POST")).toEqual([]);
    expect(asks).toBeVisible();
    expect(button("Pause it")).toBeVisible();
    await press("Keep it open");
    expect(calls("POST")).toEqual([]);
    await press("Pause Shop");
    fetched.mockImplementationOnce(async () => {
      all.phones = []; // the service keeps no temporary phone that is closed
      return new Response(null, { status: 204 });
    });
    await press("Pause it");
    await waitFor(() => expect(screen.queryByRole("article", { name: "Shop" })).toBeNull());
    expect(screen.getByText("“Shop” was made for one time and is gone. Its app is still here.")).toHaveAttribute("role", "status");
    expect(router.replace, "he reads that first").not.toHaveBeenCalled();
  });

  it("say of one without an app what is true of it", async () => {
    all.phones = [phone({ name: "Mine", app: "", apps: [], stays: false, state: "running", opening: { ...running, app: "" } })];
    await show();
    const picture = screen.getByRole("article", { name: "Mine" });
    expect(picture.querySelectorAll(".letter"), "no app without a name is drawn on it").toHaveLength(0);
    expect(screen.getByText("No app that you brought is on a phone.")).toBeVisible();
    await press("Pause Mine");
    expect(screen.getByRole("dialog", { name: "Pause Mine?" })).toHaveTextContent("It was made for one time, so it goes for good.");
    expect(screen.getByRole("dialog", { name: "Pause Mine?" })).not.toHaveTextContent("Its app");
    fetched.mockImplementationOnce(async () => {
      all.phones = [];
      return new Response(null, { status: 204 });
    });
    await press("Pause it");
    expect(await screen.findByText("“Mine” was made for one time and is gone. You can make a new one at any time.")).toBeVisible();
  });

  it("say what there is, for how long, and lead to more in time", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    all.credit = money(14.5);
    await show();
    expect(screen.getByText(/You have 14\.5 GRID for phones, enough for 29 minutes\./)).toBeVisible();
    expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
  });

  it.each([0, 0.4, -3])("with %d GRID their button leads to buying instead of an error", async (left) => {
    all.credit = money(left);
    await show();
    expect(screen.queryByRole("button", { name: "Open Shop" })).toBeNull();
    expect(screen.getByRole("link", { name: "Buy to open Shop" })).toHaveAttribute("href", `/phones/${ONE}?workspace=${WORKSPACE}`);
  });

  it("do not shut him out of one that runs on its last GRID", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    all.credit = money(0.5, 0);
    await show();
    expect(screen.getByRole("button", { name: "Go in Shop" })).toBeEnabled();
  });

  it("have one sentence for all that are open: they use the same GRID", async () => {
    all.phones = [phone({ state: "running", opening: running }), phone({ id: TWO, name: "Other", platform: "ios", state: "running", opening: running })];
    all.credit = money(6.5, 1);
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Both phones are open.");
    expect(screen.getByText(/^Two phones are open/)).toHaveTextContent(
      "Two phones are open: together 1 GRID a minute. You have 6.5 GRID for phones, enough for 6 minutes. Buy GRID",
    );
    expect(screen.getAllByText(/enough for/)).toHaveLength(1);
  });

  it("have a field to find one, from six on, and stand in rows on a mobile", async () => {
    all.phones = Array.from({ length: 6 }, (_, i) => phone({ id: String(i).repeat(32), name: `Phone ${i}` }));
    await show();
    expect(screen.getAllByRole("article")).toHaveLength(6);
    expect(screen.getAllByRole("list", { name: "Phones" })).toHaveLength(2);
    fireEvent.change(screen.getByLabelText("Find a phone"), { target: { value: "phone 3" } });
    expect(screen.getAllByRole("article")).toHaveLength(1);
    fireEvent.change(screen.getByLabelText("Find a phone"), { target: { value: "none of them" } });
    expect(screen.getByText("No phone has this name.")).toBeVisible();
    cleanup();
    all.phones.pop();
    await show();
    expect(screen.queryByLabelText("Find a phone")).toBeNull();
  });

  it("show each app once, with the phones that have it, and lead to one more", async () => {
    all.whole = ["android"];
    all.phones = [phone({ name: "One", apps: [SHOP, NOTES] }), phone({ id: TWO, name: "Two", apps: [SHOP] })];
    await show();
    const list = screen.getByRole("list", { name: "Apps" });
    expect(within(list).getAllByRole("listitem").map((o) => o.textContent)).toEqual([expect.stringContaining("ShopOn One and Two"), expect.stringContaining("NotesOn One")]);
    await press("Bring an app");
    expect(screen.getByRole("link", { name: "On this one Two" })).toHaveAttribute("href", `/phones/${TWO}?workspace=${WORKSPACE}&bring=1`);
    cleanup();
    all.phones.pop();
    await show();
    expect(screen.getByRole("link", { name: "Bring an app" })).toHaveAttribute("href", `/phones/${ONE}?workspace=${WORKSPACE}&bring=1`);
  });

  it("come back after they were deleted", async () => {
    all.phones = [phone({ state: "deleted", gone_at: "2027-01-02T10:00:00Z" }), phone({ id: TWO, name: "Other" })];
    await show();
    expect(screen.queryByRole("article", { name: "Shop" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Deleted" })).toBeVisible();
    expect(screen.getByText(/You can bring it back until/)).toBeVisible();
    await press("Bring it back Shop");
    await waitFor(() => expect(card()).toBeVisible());
    expect(screen.queryByRole("heading", { name: "Deleted" })).toBeNull();
  });

  it("say that no new one can be made now", async () => {
    all.platforms = [];
    await show();
    expect(screen.getByText("New phones are closed for a moment. The ones that you have stay here.")).toBeVisible();
    expect(screen.queryByRole("link", { name: "New phone" })).toBeNull();
    expect(card()).toBeVisible();
  });

  it("are not said to be none when nobody knows it", async () => {
    refused["GET /"] = [502, "bff_unreachable"];
    await show();
    expect(screen.getByRole("alert")).toHaveTextContent("They cannot be shown right now. They are not lost.");
    expect(router.replace).not.toHaveBeenCalled();
    await press("Try again");
    await waitFor(() => expect(card()).toBeVisible());
  });

  it("stay when the service does not answer for a while, and say so", async () => {
    await show();
    refused["GET /"] = [502, "bff_unreachable"];
    await act(async () => void (await vi.advanceTimersByTimeAsync(5_000)));
    expect(card()).toBeVisible();
    expect(screen.getByText(/This is not the newest state/)).toBeVisible();
    all.phones[0]!.name = "New name";
    await act(async () => void (await vi.advanceTimersByTimeAsync(5_000)));
    expect(card("New name")).toBeVisible();
    expect(screen.queryByText(/This is not the newest state/)).toBeNull();
  });
});

describe("the page about a phone", () => {
  const show = async (bring = false) => {
    render(<OnePhone id={ONE} bring={bring} />);
    await waitFor(() => expect(screen.queryByText("One moment.")).toBeNull());
    await act(async () => {});
  };
  const news = () => screen.getAllByRole("status")[0]!.textContent;

  const [today, before] = [new Date(NOW - 1_000), new Date(NOW - 400 * 86_400_000)];
  const at = `at ${today.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`;
  const data = { version: 7, saved_at: today.toISOString() };
  const gone = { at: today.toISOString(), reason: "device_lost" };
  it.each<[string, Partial<Phone>, string | undefined]>([
    ["never opened", {}, "What you do on it is saved."],
    ["closed", { data }, `Saved ${at}. Its apps and their files stay, open apps are closed.`],
    ["open", { state: "running" }, "It is saved every five minutes, and when you pause it."],
    ["open, and saved", { state: "running", data }, `It is saved every five minutes, and when you pause it. Last ${at}.`],
    ["just closed", { state: "saving", data }, "What you did on it is being saved."],
    ["its Mac does not answer", { state: "saving", data, last: gone }, `If its Mac comes back in the next minutes, it saves what you did last. If not, the phone opens as it was ${at}.`],
    ["its Mac does not answer, and nothing was saved", { state: "saving", last: gone }, "If its Mac comes back in the next minutes, it saves what you did last. If not, that is lost."],
    ["he has closed it while its Mac had no line", { state: "saving", data, last: { at: today.toISOString(), reason: "paused", away: true } }, `If its Mac comes back in the next minutes, it saves what you did last. If not, the phone opens as it was ${at}.`],
    ["its Mac has gone", { trouble: "cut_off", data }, `It opens as it was ${at}. Anything you did after that is lost: the Mac stopped before it could save it.`],
    ["its Mac has gone at once", { trouble: "cut_off" }, "Anything you did on it is lost: the Mac stopped before it could save it."],
    ["too much in it", { trouble: "too_large", data }, `It opens as it was ${at}. Anything you did after that is lost: there is more on it than we can save, and its app counts too. Delete large files on it, such as downloads.`],
    ["too much in it, with several apps", { trouble: "too_large", data, apps: [SHOP, NOTES] }, `It opens as it was ${at}. Anything you did after that is lost: there is more on it than we can save, and its apps count too. Take one off that you do not need, or delete large files on it, such as downloads.`],
    ["too much in an iPhone, which is saved without its apps", { platform: "ios", trouble: "too_large", data, apps: [SHOP, NOTES] }, `It opens as it was ${at}. Anything you did after that is lost: there is more on it than we can save. Delete large files on it, such as downloads.`],
    ["the store was away", { trouble: "not_sent", data }, `It opens as it was ${at}. Anything you did after that is lost: it could not be saved. That was our fault.`],
    ["does not start with it", { trouble: "unreadable", data }, `It did not start with what was saved ${at}. Open it, and choose how it goes on.`],
    ["a Mac with an older system", { trouble: "other_system", data }, "The Mac did not fit what is saved on it. Nothing is lost. Try again later."],
    ["not kept", { keeps_data: false }, "What you do on it is not kept: each time you open it, it starts fresh."],
    ["not kept any more", { keeps_data: false, data }, "What is saved on it is safe, but we cannot reach it at the moment."],
    ["temporary", { stays: false, keeps_data: false }, undefined],
  ])("says what becomes of the things that he does on it: %s", async (_, part, words) => {
    all.phones = [phone({ keeps_data: true, ...part })];
    await show();
    expect(saved(all.phones[0]!)).toBe(words);
    expect(screen.getByRole("heading", { name: "What it keeps" }).closest("section")).toHaveTextContent(words ?? "When you pause it, it goes for good");
  });

  it("names the day when that was not today", () => {
    expect(when(before.toISOString())).toBe(
      `on ${before.toLocaleDateString(undefined, { day: "numeric", month: "long" })} at ${before.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`,
    );
  });

  it.each<[string, Partial<Phone>, RegExp]>([
    ["paused", { keeps_data: true, data, last: { at: today.toISOString(), reason: "paused" } }, /^Paused at .*\. Its apps and their files stay, open apps are closed\.$/],
    ["did not open", { last: { at: today.toISOString(), reason: "start_failed" } }, /^Shop did not open\. Its Mac brought no picture in time\. It cost you nothing/],
    ["its Mac went away", { keeps_data: true, data, last: gone }, /^The Mac under it went away\. That was not your fault\. Shop was saved at .*Open it again: its apps and their files are there as they were then\.$/],
    ["lost its place", { last: { at: today.toISOString(), reason: "left" } }, /^You lost your place\. /],
    ["an unknown word", { last: { at: today.toISOString(), reason: "a_new_word" } }, /^Shop has stopped\. /],
    ["in line", { state: "running", opening: { ...running, state: "waiting" } }, /^It waits for a Mac\. It costs nothing until it is open\.$/],
    [
      "no Mac can",
      { state: "running", opening: { ...running, state: "waiting", none_can: true, could_run: "a Mac with macOS 26 or newer", platform: "ios" } },
      /^No connected Mac can open it right now\. A Mac with macOS 26 or newer can\. It opens by itself when one is there\. It costs nothing until it is open\.$/,
    ],
    ["open", { state: "running", opening: running, cost: { ...COST, used_minutes: 13, used: grid(6.5) } }, /^Open, 13 minutes so far: 6\.5 GRID\.$/],
  ])("says what it does, or why it does not run: %s", async (_, part, words) => {
    all.phones = [phone(part)];
    await show();
    expect(news()).toMatch(words);
  });

  it.each([
    ["one that a person has opened", undefined, "If you only close its page, it stays open and goes on costing."],
    ["one that a program has opened", 600, "If you only close its page, it stays open and goes on costing, until nobody has touched it for 10 minutes. Then it pauses by itself."],
  ])("says what closing its page does: %s", async (_, idle_seconds, words) => {
    all.phones = [phone({ state: "running", opening: { ...running, idle_seconds }, cost: COST })];
    await show();
    expect(screen.getByRole("button", { name: /^Go in/ })).toHaveAccessibleDescription(expect.stringContaining(words));
    expect(ownerOf(all.phones[0]!).cut).toBe(`No connection. Your phone stays open and goes on costing${idle_seconds ? ", until nobody has touched it for 10 minutes" : ""}.`);
  });

  it("has the price beside its button, what there is, and what keeping it costs", async () => {
    all.phones = [phone({ keeps_data: true, data, cost: { ...COST, storage_per_day: grid(0.1), storage_gb: 1 } })];
    await show();
    expect(screen.getByRole("button", { name: "Open Shop" })).toHaveAccessibleDescription(
      "0.5 a minute for the first 20 minutes of a day, then 0.01. Never more than 24.2 a day. You have 100 GRID for phones, enough for 6 days without a pause.",
    );
    expect(screen.getByText("Keeping what is saved on it costs 0.1 GRID a day for 1 GB, also while it is paused.")).toBeVisible();
  });

  it("with no GRID left its button pays and then opens it", async () => {
    all.credit = money(0);
    shop = SHOP_OPEN;
    await show();
    await press(await screen.findByText("Buy for 2 dollars and open it").then((e) => e.textContent!));
    await waitFor(() => expect(assigned).toHaveBeenCalledWith("https://pay.example/1"));
    expect(takeWish(TOPUP)).toMatchObject({ phone: ONE });
    cleanup();
    shop = undefined;
    await show();
    expect(screen.getByRole("link", { name: "Look at my balance" })).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
    cleanup();
    all.credit = money(5, 0);
    await show();
    expect(screen.getByText(/^Your GRID are held for what is open now or has just ended\./)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Buy/ })).toBeNull();
  });

  it("gets another name", async () => {
    await show();
    await press("Change its name");
    const field = screen.getByLabelText("Its name");
    expect(field).toHaveValue("Shop");
    fireEvent.change(field, { target: { value: " For Ada " } });
    await press("Save");
    expect(calls("PATCH")).toEqual([[`/${ONE}`, { name: "For Ada" }]]);
    await waitFor(() => expect(screen.getByRole("heading", { level: 1, name: "For Ada" })).toBeVisible());
    // Nothing changed, nothing asked.
    await press("Change its name");
    await press("Save");
    expect(calls("PATCH")).toHaveLength(1);
    expect(screen.queryByLabelText("Its name")).toBeNull();
    expect(screen.getByRole("button", { name: "Change its name" })).toHaveFocus();
  });

  it("is deleted only after a question, and can come back from here", async () => {
    all.phones = [phone({ keeps_data: true, data, apps: [SHOP, NOTES] })];
    await show();
    await press("Delete Shop");
    expect(calls("DELETE")).toEqual([]);
    expect(screen.getByRole("dialog", { name: "Delete Shop?" })).toHaveTextContent("You can bring it back for 7 days. After that it is gone for good, with its apps and all that is saved on it.");
    await press("Keep it");
    expect(calls("DELETE")).toEqual([]);
    await press("Delete Shop");
    await tooSoon("Delete it");
    expect(calls("DELETE")).toEqual([]);
    await press("Delete it");
    expect(calls("DELETE")).toEqual([[`/${ONE}`, undefined]]);
    expect(router.push).toHaveBeenCalledWith(`/phones?workspace=${WORKSPACE}`);
    cleanup();
    await show();
    expect(screen.getByRole("heading", { level: 1, name: "Shop is deleted." })).toBeVisible();
    await press("Bring it back");
    await waitFor(() => expect(screen.getByRole("heading", { level: 1, name: "Shop" })).toBeVisible());
    await tooSoon(/^Open/); // it stands where "Bring it back" stood
    expect(assigned).not.toHaveBeenCalled();
    await press(/^Open/);
    expect(assigned).toHaveBeenCalledTimes(1);
  });

  it("says of a phone that is not there any more that it is gone", async () => {
    all.phones = [];
    await show();
    expect(screen.getByRole("heading", { name: "This phone is not there any more." })).toBeVisible();
  });
});

describe("the apps of a phone", () => {
  beforeEach(() => {
    all.whole = ["android"];
    all.phones = [phone({ name: "For Ada", apps: [SHOP, NOTES] })];
  });
  const show = async (bring = false) => {
    render(<OnePhone id={ONE} bring={bring} />);
    await screen.findByRole("list", { name: "Apps on it" });
    await act(async () => {});
  };
  const rows = () => within(screen.getByRole("list", { name: "Apps on it" })).getAllByRole("listitem").map((li) => li.querySelector("b")!.textContent);
  const CINEMA = new File(["an app"], "Cinema.apk");

  it.each([
    ["a phone with one app and nothing else", {}, ["ios"], "This phone has this one app. Make a new phone for another one."],
    ["a phone for one time: it has no next opening", { stays: false }, ["android"], "A phone for one time takes no other app."],
  ] as [string, Partial<Phone>, Phones["whole"], string][])("cannot become more or fewer on %s", async (_, part, whole, words) => {
    all.whole = whole;
    Object.assign(all.phones[0]!, part);
    await show();
    expect(screen.getByText(words)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Bring an app|Take it off/ })).toBeNull();
  });

  it("get one more from his device, and he sees how far it is", async () => {
    await show();
    expect(rows()).toEqual(["Shop", "Notes"]);
    await press("Bring an app");
    expect(screen.getByText(/For an Android it is a file that ends in \.apk\./)).toBeVisible();
    expect(screen.queryByText(/Your phone is open/)).toBeNull();
    await choose(CINEMA);
    const x = await upload();
    await x.at(0.5);
    expect(screen.getByRole("progressbar", { name: "Your app goes to ioGrid" })).toHaveAttribute("aria-valuenow", "50");
    expect(screen.getByRole("button", { name: "Open For Ada" }), "the phone is not held up by it").toBeEnabled();
    await x.answers(201, { ...SENT, artifact: "Cinema.apk" });
    expect(calls("POST").at(-1)).toEqual([`/${ONE}/apps`, { build_id: SENT.build_id, artifact: "Cinema.apk" }]);
    await waitFor(() => expect(rows()).toEqual(["Shop", "Notes", "Cinema"]));
    expect(screen.getByText("“Cinema” is there the next time you open the phone.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Bring an app" }), "the keyboard is where he was").toHaveFocus();
    expect(screen.queryByLabelText("File with the app")).toBeNull();
  });

  describe("the line that one is there the next time", () => {
    const line = () => screen.queryByText("“Cinema” is there the next time you open the phone.");
    const adds = async () => {
      await show(true);
      await choose(CINEMA);
      await (await upload()).answers(201, { ...SENT, artifact: "Cinema.apk" });
      await waitFor(() => expect(line()).toBeVisible());
    };
    /** The page looks again. */
    const looks = async (now: Partial<Phone>) => {
      Object.assign(all.phones[0]!, now);
      await act(async () => void window.dispatchEvent(new Event("focus")));
    };
    const over = (at: string) => ({ state: "paused", opening: undefined, last: { at, reason: "paused" } }) as const;

    it("goes when he opens it", async () => {
      await adds();
      await looks({});
      expect(line()).toBeVisible();
      await looks({ state: "running", opening: running });
      expect(line()).toBeNull();
      await looks(over("2026-12-26T10:00:00Z"));
      expect(line()).toBeNull();
    });

    it("goes when he has opened it and paused it before this page looks again", async () => {
      await adds();
      await looks(over("2026-12-26T10:00:00Z"));
      expect(line()).toBeNull();
    });

    it("stays while the phone is open without it, and until he opens it again", async () => {
      Object.assign(all.phones[0]!, { state: "running", opening: running });
      await adds();
      await looks({ state: "running", opening: { ...running } });
      expect(line()).toBeVisible();
      await looks(over("2026-12-26T10:00:00Z"));
      expect(line()).toBeVisible();
      await looks({ state: "running", opening: { ...running, number: running.number + 1 } });
      expect(line()).toBeNull();
    });
  });

  it("get one that is here already, for this kind of phone, and not one that it has", async () => {
    const [here, other] = ["d".repeat(32), "e".repeat(32)];
    apps = [
      { build_id: other, artifact: "Cinema.zip", platform: "ios", built_at: "2026-12-25T10:00:00Z" },
      { build_id: SHOP.build_id, artifact: SHOP.artifact, platform: "android", built_at: "2026-12-25T10:00:00Z" },
      { build_id: here, artifact: "Cinema.apk", platform: "android", sent: true, built_at: "2026-12-24T10:00:00Z" },
    ];
    await show(true);
    await press("Take one that is here already");
    expect(within(screen.getByRole("list", { name: "Apps that are here" })).getAllByRole("listitem")).toHaveLength(1);
    await press("Take it Cinema.apk");
    expect(calls("POST")).toEqual([[`/${ONE}/apps`, { build_id: here, artifact: "Cinema.apk" }]]);
  });

  it("say why one is not taken, and the file is not sent twice", async () => {
    refused[`POST /${ONE}/apps`] = [409, "too_many_apps"];
    await show(true);
    await choose(CINEMA);
    await (await upload()).answers(201, SENT);
    expect(await screen.findByRole("alert")).toHaveTextContent("This phone is full. Take an app off, or make a new phone for this one.");
    await press("Try again");
    await waitFor(() => expect(rows()).toHaveLength(3));
    expect(Upload.all).toHaveLength(1);
  });

  it("are taken off after a question", async () => {
    await show();
    await press("Take it off Notes");
    const asks = screen.getByRole("dialog", { name: "Take Notes off?" });
    expect(asks).toHaveTextContent("It goes from this phone, with all that it saved.");
    expect(asks).not.toHaveTextContent("The phone is open");
    await press("Keep it", asks);
    expect(calls("DELETE")).toEqual([]);
    await press("Take it off Notes");
    await tooSoon("Take it off", screen.getByRole("dialog"));
    expect(calls("DELETE")).toEqual([]);
    await press("Take it off", screen.getByRole("dialog"));
    expect(calls("DELETE")).toEqual([[`/${ONE}/apps/${NOTES.id}`, undefined]]);
    await waitFor(() => expect(rows()).toEqual(["Shop"]));
    expect(screen.queryByRole("button", { name: /^Take it off/ }), "a phone has one app at least").toBeNull();
    expect(screen.getByRole("button", { name: "Bring an app" }), "the keys go on from here").toHaveFocus();
  });

  it("can all be gone, and the first one comes again", async () => {
    all.without_app = ["android"];
    all.phones[0]!.apps = [SHOP];
    await show();
    await press("Take it off Shop");
    await press("Take it off", screen.getByRole("dialog"));
    expect(await screen.findByText("Its browser, its settings and what else comes with an Android. No app that you brought.")).toBeVisible();
    expect(screen.queryByRole("list", { name: "Apps on it" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Take it off/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Bring an app" })).toHaveFocus();
    await press("Bring an app");
    await choose(CINEMA);
    await (await upload()).answers(201, { ...SENT, artifact: "Cinema.apk" });
    await waitFor(() => expect(rows()).toEqual(["Cinema"]));
  });

  it("are not named where there are none", async () => {
    all.without_app = ["android", "ios"];
    all.phones = [phone({ name: "For Ada", app: "", apps: [], data: { version: 1, saved_at: "2026-12-26T10:00:00Z" }, keeps_data: true })];
    render(<OnePhone id={ONE} />);
    await screen.findByRole("button", { name: "Delete For Ada" });
    await press("Delete For Ada");
    const asks = screen.getByRole("dialog", { name: "Delete For Ada?" });
    expect(asks).toHaveTextContent("After that it is gone for good, with all that is saved on it.");
    cleanup();
    delete all.phones[0]!.data;
    render(<OnePhone id={ONE} />);
    await screen.findByRole("button", { name: "Delete For Ada" });
    await press("Delete For Ada");
    expect(screen.getByRole("dialog", { name: "Delete For Ada?" })).toHaveTextContent("After that it is gone for good.");
    cleanup();
    all.whole = [];
    render(<OnePhone id={ONE} />);
    expect(await screen.findByText("This phone takes no app at the moment.")).toBeVisible();
    cleanup();
    all.phones[0]!.stays = false;
    render(<OnePhone id={ONE} />);
    expect(await screen.findByText("A phone for one time takes no app later.")).toBeVisible();
  });

  it("say why one is still on it", async () => {
    refused[`DELETE /${ONE}/apps/${SHOP.id}`] = [409, "last_app"]; // another window has taken the other one off
    await show();
    await press("Take it off Shop");
    await press("Take it off", screen.getByRole("dialog"));
    expect(await screen.findByText("Shop is still on it. This phone needs one app. Bring another one first.")).toBeVisible();
  });

  it("of an open phone change the next time, and one that did not go on it says so", async () => {
    Object.assign(all.phones[0]!, { state: "running", opening: running, apps: [{ ...SHOP, not_installed: true }, { ...NOTES, waits: true, not_installed: true }] });
    await show();
    expect(screen.getByText(/^It did not go on the phone the last time\. What it saved is kept, and we try again each time you open the phone\. .* signed with another key than the version before: bring another version of it\.$/)).toBeVisible();
    expect(screen.getByText("On it the next time you open the phone.")).toBeVisible();
    await press("Bring an app");
    expect(screen.getByText(/^Your phone is open: the app is there the next time you open it\./)).toBeVisible();
    await press("Not now");
    expect(screen.getByRole("button", { name: "Bring an app" })).toHaveFocus();
    await press("Take it off Shop");
    expect(screen.getByRole("dialog", { name: "Take Shop off?" })).toHaveTextContent("The phone is open now: the app is gone the next time you open it.");
  });
});

describe("what the tokens are for", () => {
  const now = Date.parse("2026-12-26T10:00:00Z");
  const since = (seconds: number) => phone({ state: "running", opening: { ...running, picture_at: new Date(now - seconds * 1000).toISOString() } });

  it.each<[number, string | undefined, string, number]>([
    [0, undefined, "1", 0.5],
    [59, "0", "1", 0.5],
    [61, grid(5), "2", 1],
    // The clock here is ten minutes ahead: no more than what is taken off.
    [660, grid(1), "2", 1],
    [-30, undefined, "1", 0.5],
  ])("each started minute counts: %d seconds, taken off %s", (seconds, used, minutes, tokens) => {
    const so_far = usedSoFar(since(seconds), { ...money(100), used }, now);
    expect(String(so_far?.minutes)).toBe(minutes);
    expect(so_far?.tokens).toBe(grid(tokens));
  });

  it("says nothing before the first picture, or without a price", () => {
    expect(usedSoFar(phone({ state: "running", opening: running }), money(100), now)).toBeUndefined();
    expect(usedSoFar(since(10), undefined, now)).toBeUndefined();
    expect(usedSoFar(since(10), { ...money(100), prices_per_minute: {} }, now)).toBeUndefined();
  });

  it("is one sum for all open phones", () => {
    const open = [since(1), since(1), since(1)];
    expect(together(open, money(100))).toEqual({ text: "Three phones are open: together 1.5 GRID a minute. You have 100 GRID for phones, enough for 66 minutes.", little: false });
    expect(together(open.slice(1), money(1))).toEqual({ text: "Two phones are open: together 1 GRID a minute. You have 1 GRID for phones, enough for 1 minute.", little: true });
    expect(together(open.slice(1), money(0.5))?.text).toBe("Two phones are open: together 1 GRID a minute. You have no GRID for phones.");
    expect(together(open.slice(2), money(100))).toBeUndefined();
    expect(together(open, undefined)).toBeUndefined();
    expect(together(open, { ...money(100), prices_per_minute: {} })).toBeUndefined();
  });
});

describe("an app whose file is gone", () => {
  const having = (...apps: string[]) => phone({ whole: true, apps: apps.map((app) => ({ id: app, app, build_id: app, artifact: "a.apk" })) });
  const says = (...apps: string[]) => stopped("app_gone", having(...apps));

  it("can be brought again, and the phone goes on as it was", () => {
    expect(says("Shop", "Notes")).toMatchObject({ title: "An app is missing.", text: expect.stringMatching(/^We do not have the file of one of its apps any more\..* Bring it again, and the phone goes on as it was\.$/) });
    expect(says("Shop").text).toMatch(/^We do not have the file of Shop any more\. Everything it saved is kept\. Bring it again/);
  });

  it.each([["Shop"], ["Shop", "Notes"]])("cannot be brought while its phone takes none: %s", (...apps) => {
    const { text } = stopped("app_gone", { ...having(...apps), whole: false });
    expect(text).toMatch(/Everything it saved is kept\. This phone takes no app at the moment, so make a new one with yours\.$/);
    expect(text).not.toMatch(/again/);
  });

  it("is named by the phone itself too", () => {
    const one = phone({ apps: [{ id: "a", app: "Shop", build_id: "b", artifact: "a.apk" }], last: { at: "2026-12-26T10:00:00Z", reason: "app_gone" } });
    expect(ownerOf(one).ended({ reason: "app_gone" }).title).toBe("An app is missing.");
    expect(noLonger({ ...one, state: "paused" }).title).toBe("An app is missing.");
  });
});

describe("words", () => {
  const read = (file: string) => readFileSync(path.resolve(__dirname, "../../../coordinator/services/build-gateway/internal", file), "utf8");
  const all = (file: string, pattern: RegExp) => [...read(file).matchAll(pattern)].map((m) => m[1]!);
  const unknown = why(new ApiError(500, "a_new_word", ""));

  it("each no to an owner has its sentence", () => {
    const codes = [
      ...all("phones/phones.go", /Refusal\{Code: "([a-z_]+)"/g),
      ...all("phones/apps.go", /Refusal\{Code: "([a-z_]+)"/g),
      // The others there are for a machine.
      ...[...read("phones/data.go").split("// Refusals for the owner.")[1]!.matchAll(/Refusal\{Code: "([a-z_]+)"/g)].map((m) => m[1]!),
      ...all("demos/apps.go", /&Refusal\{"([a-z_]+)"/g),
      ...all("demos/demos.go", /ErrSaving += &Refusal\{"([a-z_]+)"/g),
      ...["app_for_real_iphone", "app_wrong_processor", "app_needs_newer_android", "app_too_large", "app_gone", "no_app", "switched_off", "too_many_for_workspace", "too_many_starts"].filter((c) =>
        read("demos/demos.go").includes(`"${c}"`),
      ),
      ...["too_large", "too_much_stored", "store_full", "store_unavailable", "transfer_broke_off", "busy"].filter((c) => read("server/routes.go").includes(`"${c}"`)),
      ...["NotAnApp", "UnsafePath", "Ambiguous", "TooLarge", "Damaged"].map((n) => all("archive/archive.go", new RegExp(`\\b${n} += "([a-z_]+)"`, "g"))[0]!),
    ];
    expect(new Set(codes).size).toBe(42);
    expect(codes.filter((c) => why(new ApiError(422, c, "")) === unknown)).toEqual([]);
  });

  it("each reason with which a phone stops has its sentence", () => {
    // No end and no visitor of a link comes to a phone that has an owner, and its link never ends.
    const others = ["time_over", "link_ended", "interrupted"];
    const reasons = all("demos/demos.go", /\bReason = "([a-z_]+)"/g).filter((r) => !others.includes(r));
    expect(reasons).toContain("paused");
    expect(reasons.filter((r) => stopped(r).title === stopped("a_new_word").title)).toEqual([]);
    // And none of them speaks of anything that he does not know.
    expect(reasons.map((r) => Object.values(stopped(r)).join(" ")).join(" ")).not.toMatch(/token|machine|workspace|simulator|demo/i);
  });
});
