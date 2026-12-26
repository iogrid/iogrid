/** The page with all phones of a workspace, with a made-up service. web/tests has the real one, in a browser. */
import { readFileSync } from "node:fs";
import path from "node:path";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { MyPhones } from "@/app/customer/phones/my-phones";
import { ApiError } from "@/lib/api";
import { noLonger, ownerOf, saved, stopped, together, usedSoFar, when, why, type Phone, type PhoneApp, type Phones } from "@/lib/phones";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const [ONE, TWO] = ["a".repeat(32), "b".repeat(32)];
const PLACE = "/api/v1/customer/phones";
const GRID = 1_000_000_000n;
const grid = (n: number) => String((BigInt(Math.round(n * 10)) * GRID) / 10n);

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null }), NOT_YOURS: "" }));

const phone = (part: Partial<Phone> = {}): Phone => ({ id: ONE, name: "Shop", app: "Shop", platform: "android", stays: true, state: "paused", ...part });
const running = { number: 1, state: "running" as const, app: "Shop", waited_seconds: 1 };
const money = (balance: number, available = balance) => ({
  balance: grid(balance),
  available: grid(available),
  frozen: false,
  prices_per_minute: { ios: grid(0.5), android: grid(0.5) },
});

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
  const call = `${method} ${path.replace(PLACE, "") || "/"}`;
  const no = refused[call];
  if (no) {
    delete refused[call];
    return Response.json({ error: no[1], message: "in words for a developer" }, { status: no[0] });
  }
  const [, id, step] = path.replace(PLACE, "").split("/");
  const about = all.phones.find((p) => p.id === id);
  switch (call.replace(ONE, "{id}").replace(TWO, "{id}")) {
    case "GET /":
      return Response.json(all);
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
      about!.name = body!.name as string;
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

const show = async () => {
  render(<MyPhones />);
  await waitFor(() => expect(screen.queryByText("Looking for your phones…")).toBeNull());
  await act(async () => {});
};
const press = (name: string | RegExp, within_: HTMLElement = document.body) => act(async () => void fireEvent.click(within(within_).getByRole("button", { name })));
const calls = (method: string) => asked.filter((a) => a.method === method).map(({ path, body }) => [path.replace(PLACE, ""), body]);
const card = (name = "Shop") => screen.getByRole("article", { name });
const file = new File(["an app"], "Shop.apk");
const choose = (f = file) => act(async () => void fireEvent.change(screen.getByLabelText("File with the app"), { target: { files: [f] } }));
const upload = async () => {
  await waitFor(() => expect(Upload.all.at(-1)?.sent).toBeDefined());
  return Upload.all.at(-1)!;
};
const SENT = { build_id: "c".repeat(32), artifact: "Shop.apk", app: "Shop", platform: "android" };

beforeEach(() => {
  all = { phones: [phone()], platforms: ["android"], credit: money(100) };
  apps = [];
  refused = {};
  asked = [];
  Upload.all = [];
  sessionStorage.clear();
  vi.stubGlobal("fetch", fetched);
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

describe("a new phone", () => {
  beforeEach(() => {
    all.phones = [];
  });

  it("is the first thing for somebody who has none, and an app from his device is enough", async () => {
    await show();
    expect(screen.getByRole("heading", { name: "New phone" })).toBeVisible();
    expect(screen.queryByText("Cancel")).toBeNull();
    expect(screen.queryByLabelText("App"), "he has no builds, so nothing asks for one").toBeNull();
    expect(screen.getByLabelText(/It stays/)).toBeChecked();

    await choose();
    await press("Make the phone");
    const x = await upload();
    expect(calls("POST")).toEqual([["/apps", { workspace_id: WORKSPACE, file_name: "Shop.apk", bytes: file.size }]]);
    expect([x.method, x.url, x.headers.Authorization, x.sent]).toEqual(["PUT", "https://build.example/v1/phones/apps/1", "Bearer a.permit", file]);

    await x.at(0.42);
    const bar = screen.getByRole("progressbar", { name: "Sending the app" });
    expect(bar).toHaveAttribute("aria-valuenow", "42");
    expect(screen.getByText(/^42%: /)).toBeVisible();
    await x.at(1);
    expect(screen.getByText("The file is here. Looking into it…")).toBeVisible();
    expect(calls("POST")).toHaveLength(1);

    await x.answers(201, SENT);
    expect(calls("POST").at(-1)).toEqual(["", { workspace_id: WORKSPACE, build_id: SENT.build_id, artifact: "Shop.apk", name: "", temporary: false }]);
    await waitFor(() => expect(within(card()).getByRole("button", { name: "Open" })).toHaveFocus());
  });

  it.each([
    [422, "app_for_real_iphone", "This package is for real iPhones. A phone in the browser needs the simulator version."],
    [400, "app_is_bundle", /needs the \.apk/],
    [400, "wrong_file", /ends with \.apk/],
    [403, "iphone_not_open", "iPhones are not open for your workspace yet. Android phones are."],
    [413, "too_much_stored", /take up all the room you have.*7 days later/],
    [500, "internal", "That did not work. Please try again in a minute."],
  ])("says why a file is not taken before it is sent: %i %s", async (status, code, sentence) => {
    refused["POST /apps"] = [status, code];
    await show();
    await choose();
    await press("Make the phone");
    expect(await screen.findByRole("alert")).toHaveTextContent(sentence);
    expect(Upload.all, "nothing was sent").toHaveLength(0);
    // And he may try again at once.
    await press("Make the phone");
    expect((await upload()).sent).toBe(file);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it.each([
    [422, "app_wrong_processor", /arm64-v8a/],
    [422, "app_needs_newer_android", /newer Android than 14/],
    [422, "package_unsafe_path", /lead out of the app/],
    [422, "package_damaged", /damaged/],
    [401, "bad_permit", /took too long/],
    [507, "store_full", /cannot keep files/],
    [502, undefined, "That did not work. Please try again in a minute."],
  ])("says why a file is not taken after it was sent: %i %s", async (status, error, sentence) => {
    await show();
    await choose();
    await press("Make the phone");
    await (await upload()).answers(status, error && { error });
    expect(await screen.findByRole("alert")).toHaveTextContent(sentence);
    expect(calls("POST"), "no phone was made").toHaveLength(1);
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("says that the connection broke, and stops when he wants it", async () => {
    await show();
    await choose();
    await press("Make the phone");
    const first = await upload();
    await act(async () => first.onerror!());
    expect(screen.getByRole("alert")).toHaveTextContent("The connection broke");
    await press("Make the phone");
    await waitFor(() => expect(Upload.all).toHaveLength(2));
    await waitFor(() => expect(Upload.all[1]!.sent).toBeDefined());
    await Upload.all[1]!.at(0.1);
    await press("Stop");
    expect(Upload.all[1]!.aborted).toBe(true);
    expect(screen.queryByRole("alert"), "he knows it himself").toBeNull();
    expect(screen.getByRole("button", { name: "Make the phone" })).toBeEnabled();
  });

  it("does not send a file twice when only the phone could not be made", async () => {
    refused["POST /"] = [409, "too_many_phones"];
    await show();
    await choose();
    await press("Make the phone");
    await (await upload()).answers(201, SENT);
    expect(await screen.findByRole("alert")).toHaveTextContent("You have too many phones");
    await press("Make the phone");
    await waitFor(() => expect(card()).toBeVisible());
    expect(Upload.all).toHaveLength(1);
  });

  it("does not send for minutes what is too large", async () => {
    await show();
    const large = new File(["an app"], "Large.apk");
    Object.defineProperty(large, "size", { value: 312 << 20 });
    await choose(large);
    await press("Make the phone");
    expect(screen.getByRole("alert")).toHaveTextContent("This file is too large: it has 312.0 MB, and an app may have 250.0 MB.");
    expect(calls("POST")).toEqual([]);
  });

  it.each([
    [["android"], "Until you delete it, with all that you do in it."],
    [[], "Until you delete it. What you do in it is not saved yet."],
  ] as [Phones["keeps_data"], string][])("says what stays, and on whose Mac it is: %j", async (keeps_data, words) => {
    Object.assign(all, { platforms: ["android"], keeps_data });
    await show();
    expect(screen.getByText(words)).toBeVisible();
    expect(screen.getByText(/runs on a Mac that belongs to a member of ioGrid and that we have checked. Its owner could look at your app/)).toBeVisible();
  });

  it("says of an empty file that it is empty", async () => {
    await show();
    await choose(new File([], "Shop.apk"));
    await press("Make the phone");
    expect(screen.getByRole("alert")).toHaveTextContent("This file is empty. Choose another one.");
    expect(Upload.all).toHaveLength(0);
    expect(calls("POST")).toEqual([]);
  });

  it("asks for an app before all else", async () => {
    await show();
    await press("Make the phone");
    expect(screen.getByRole("alert")).toHaveTextContent("Choose an app first.");
    expect(calls("POST")).toEqual([]);
  });

  it("takes the app of a build, a name, and that it is temporary", async () => {
    apps = [
      { build_id: "d".repeat(32), artifact: "New.apk", platform: "android", git_ref: "main", built_at: "2026-12-25T10:00:00Z" },
      { build_id: "e".repeat(32), artifact: "Old.apk", platform: "android", sent: true, built_at: "2026-12-24T10:00:00Z" },
    ];
    await show();
    fireEvent.click(await screen.findByLabelText("An app that is here already"));
    const list = screen.getByLabelText("App");
    expect(within(list).getAllByRole("option").map((o) => o.textContent)).toEqual([expect.stringMatching(/^New.apk, built from main on /), expect.stringMatching(/^Old.apk, from your device on /)]);
    fireEvent.change(list, { target: { value: `${"e".repeat(32)}/Old.apk` } });
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: "  For Ada " } });
    fireEvent.click(screen.getByLabelText(/Temporary/));
    await press("Make the phone");
    expect(calls("POST")).toEqual([["", { workspace_id: WORKSPACE, build_id: "e".repeat(32), artifact: "Old.apk", name: "For Ada", temporary: true }]]);
    expect(await screen.findByText("Android with Shop, temporary")).toBeVisible();
  });

  it("offers what there is for this workspace", async () => {
    await show();
    expect(screen.getByText("For now your phones are Android phones.")).toBeVisible();
    expect(screen.getByText("An Android app (.apk).")).toBeVisible();
    cleanup();
    all.platforms = ["android", "ios"];
    await show();
    expect(screen.queryByText("For now your phones are Android phones.")).toBeNull();
    expect(screen.getByText(/an iPhone app for the simulator \(\.zip\)/)).toBeVisible();
    cleanup();
    all.platforms = ["ios"];
    await show();
    expect(screen.getByText("For now your phones are iPhones.")).toBeVisible();
    expect(screen.queryByText(/Android app/)).toBeNull();
  });

  it("says what it will cost before he chooses an app", async () => {
    const cost = () => screen.queryByText(/for each started minute/)?.textContent;
    await show();
    expect(cost()).toBe("While it is open, it costs 0.5 GRID for each started minute. Paused, it costs nothing.");
    expect(screen.getByRole("button", { name: "Make the phone" })).toHaveAccessibleDescription(cost());
    cleanup();
    all.platforms = ["android", "ios"];
    await show();
    expect(cost()).toBe("While it is open, it costs 0.5 GRID for each started minute. Paused, it costs nothing.");
    cleanup();
    all.credit!.prices_per_minute.ios = grid(1);
    await show();
    expect(cost()).toBe("While it is open, an Android phone costs 0.5 GRID and an iPhone 1 GRID for each started minute. Paused, it costs nothing.");
    cleanup();
    all.credit!.prices_per_minute = { android: grid(0.5) };
    await show();
    expect(cost(), "half a price list is none").toBeUndefined();
    cleanup();
    delete all.credit;
    await show();
    expect(cost()).toBeUndefined();
  });

  it("is in the list as soon as it is made, and the empty form does not come back", async () => {
    await show();
    await choose();
    await press("Make the phone");
    const x = await upload();
    refused["GET /"] = [503, "busy"]; // the list itself answers later
    await x.answers(201, SENT);
    await waitFor(() => expect(within(card()).getByRole("button", { name: "Open" })).toHaveFocus());
    expect(screen.queryByRole("heading", { name: "New phone" })).toBeNull();
  });

  it("asks for no file when no kind of phone is open", async () => {
    all.platforms = [];
    all.phones = [phone()];
    await show();
    expect(screen.getByText(/New phones are switched off at the moment\. The ones that you have stay here\./)).toBeVisible();
    expect(screen.queryByRole("button", { name: "New phone" })).toBeNull();
    expect(card()).toBeVisible();
    cleanup();
    all.phones = [];
    render(<MyPhones />);
    expect(await screen.findByText(/New phones are switched off at the moment\. Please try again later\./)).toBeVisible();
    expect(screen.queryByText("Choose a file")).toBeNull();
  });
});

describe("the tokens on a card", () => {
  const cost = () => within(card()).getByText(/started minute|by the minute/).textContent;
  const buys = () => within(card()).queryByRole("link", { name: /Buy tokens/ });

  it("shows the price, what there is, and how long that lasts", async () => {
    await show();
    expect(cost()).toBe("0.5 GRID for each started minute, counted from the moment your phone is there. You have 100 GRID for phones, enough for 200 minutes.");
    expect(buys()).toBeNull();
  });

  it("leads to buying while a little is left", async () => {
    all.credit = money(14.5);
    await show();
    expect(cost()).toContain("You have 14.5 GRID for phones, enough for 29 minutes.");
    expect(buys()).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    expect(within(card()).getByRole("button", { name: "Open" })).toBeEnabled();
  });

  it.each([0, 0.4, -3])("with %d GRID its button leads to buying instead of an error", async (left) => {
    all.credit = money(left);
    await show();
    expect(within(card()).queryByRole("button", { name: "Open" })).toBeNull();
    expect(buys()).toHaveTextContent("Buy tokens to open it");
    expect(cost()).toContain("You have no tokens for phones left.");
  });

  it("does not promise minutes that are held for something else", async () => {
    all.credit = money(5, 0);
    await show();
    expect(within(card()).queryByRole("button", { name: "Open" })).toBeNull();
    expect(within(card()).getByRole("link", { name: "Buy more tokens" })).toHaveAttribute("href", `/customer/billing?workspace=${WORKSPACE}`);
    expect(cost()).toContain("You have 5 GRID for phones, and they are reserved for what runs now or has just ended. What is not used comes back when that is counted.");
    expect(cost()).not.toMatch(/enough for|no tokens for phones left/);
  });

  it("says once for all open phones how long the tokens last", async () => {
    all.phones = [phone({ state: "running", opening: running }), phone({ id: TWO, name: "Other", platform: "ios", state: "running", opening: running })];
    all.credit = money(6.5, 1);
    await show();
    expect(screen.getByText(/^Two phones are open/)).toHaveTextContent(
      "Two phones are open: together 1 GRID a minute. You have 6.5 GRID for phones, enough for 6 minutes. Buy tokens",
    );
    expect(screen.getAllByText(/enough for/)).toHaveLength(1);
    expect(screen.getAllByRole("link", { name: "Buy tokens" })).toHaveLength(1);
    for (const name of ["Shop", "Other"]) {
      expect(within(card(name)).getByText(/started minute/)).toHaveTextContent(
        "0.5 GRID for each started minute, counted from the moment your phone is there. It goes on until you pause it, also when you close its window.",
      );
    }
  });

  it("promises nothing for a second phone while the first one uses the tokens", async () => {
    all.phones = [phone({ state: "running", opening: running }), phone({ id: TWO, name: "Other" })];
    all.credit = money(10, 5);
    await show();
    expect(cost()).toContain("You have 10 GRID for phones, enough for 20 minutes.");
    expect(within(card("Other")).getByText(/started minute/).textContent).toBe("0.5 GRID for each started minute, counted from the moment your phone is there.");
    expect(within(card("Other")).getByRole("button", { name: "Open" })).toBeEnabled();
    expect(screen.queryByText(/phones are open/)).toBeNull();
  });

  it("does not shut him out of a phone that runs on its last tokens", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    all.credit = money(0.5, 0);
    await show();
    expect(within(card()).getByRole("button", { name: "Open" })).toBeEnabled();
    expect(cost()).toContain("It goes on until you pause it, also when you close its window.");
    expect(buys()).toHaveTextContent(/^Buy tokens$/);
  });

  it("does not make up numbers when nobody knows them", async () => {
    all.credit = undefined;
    await show();
    expect(cost()).toBe("It uses tokens by the minute, counted from the moment your phone is there.");
    expect(within(card()).getByRole("button", { name: "Open" })).toBeEnabled();
  });

  it("says when the tokens cannot be used", async () => {
    all.credit = { ...money(50), frozen: true };
    await show();
    expect(cost()).toContain("Your tokens cannot be used right now.");
    expect(within(card()).queryByRole("button", { name: "Open" })).toBeNull();
  });
});

/** Two apps on one phone. */
const [SHOP, NOTES] = [
  { id: "1".repeat(32), app: "Shop", build_id: "8".repeat(32), artifact: "Shop.apk" },
  { id: "2".repeat(32), app: "Notes", build_id: "9".repeat(32), artifact: "Notes.apk" },
] as const;

describe("a phone", () => {
  const status = () => within(card()).getByRole("status").textContent;

  const [today, before] = [new Date(Date.now() - 1_000), new Date(Date.now() - 400 * 86_400_000)];
  const at = `at ${today.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`;
  const data = { version: 7, saved_at: today.toISOString() };
  const gone = { at: today.toISOString(), reason: "device_lost" };
  it.each<[string, Partial<Phone>, string | undefined]>([
    ["never opened", {}, "What you do in it is saved."],
    ["closed", { data }, `Saved ${at}. It opens as you left it.`],
    ["open", { state: "running" }, "What you do in it is saved every five minutes, and when you pause it."],
    ["open, and saved", { state: "running", data }, `What you do in it is saved every five minutes, and when you pause it. Saved last ${at}.`],
    ["just closed", { state: "saving", data }, "What you did in it is being saved."],
    ["its Mac does not answer", { state: "saving", data, last: gone }, `If its machine comes back in the next minutes, it saves what you did last. If not, the phone opens as it was ${at}.`],
    ["its Mac does not answer, and nothing was saved", { state: "saving", last: gone }, "If its machine comes back in the next minutes, it saves what you did last. If not, that is lost."],
    ["he has closed it while its Mac had no line", { state: "saving", data, last: { at: today.toISOString(), reason: "paused", away: true } }, `If its machine comes back in the next minutes, it saves what you did last. If not, the phone opens as it was ${at}.`],
    ["its Mac has gone", { trouble: "cut_off", data }, `It opens as it was ${at}. Anything you did after that is lost: the machine stopped before it could save it.`],
    ["its Mac has gone at once", { trouble: "cut_off" }, "Anything you did in it is lost: the machine stopped before it could save it."],
    ["too much in it", { trouble: "too_large", data }, `It opens as it was ${at}. Anything you did after that is lost: there is more in it than we can save, and its app counts too. Delete large files in it, such as downloads.`],
    ["too much in it, with several apps", { trouble: "too_large", data, apps: [SHOP, NOTES] }, `It opens as it was ${at}. Anything you did after that is lost: there is more in it than we can save, and its apps count too. Remove one that you do not need, or delete large files in it, such as downloads.`],
    ["too much in an iPhone, which is saved without its apps", { platform: "ios", trouble: "too_large", data, apps: [SHOP, NOTES] }, `It opens as it was ${at}. Anything you did after that is lost: there is more in it than we can save. Delete large files in it, such as downloads.`],
    ["the store was away", { trouble: "not_sent", data }, `It opens as it was ${at}. Anything you did after that is lost: it could not be saved. That was our fault.`],
    ["does not start with it", { trouble: "unreadable", data }, `It did not start with what was saved ${at}. Open it, and choose how it goes on.`],
    ["a Mac with an older system", { trouble: "other_system", data }, "The machine did not fit what is saved in it. Nothing is lost. Please try again later."],
    ["not kept", { keeps_data: false }, "What you do in it is not saved: each time you open it, its app starts fresh."],
    ["not kept any more", { keeps_data: false, data }, "What is saved in it is safe, but we cannot reach it at the moment."],
    ["temporary", { stays: false, keeps_data: false }, undefined],
  ])("says what becomes of the things that he does in it: %s", async (_, part, words) => {
    all.phones = [phone({ keeps_data: true, ...part })];
    await show();
    expect(saved(all.phones[0]!)).toBe(words);
    if (words) expect(within(card()).getByText(words)).toBeVisible();
  });

  it("names the day when that was not today", () => {
    expect(when(before.toISOString())).toBe(
      `on ${before.toLocaleDateString(undefined, { day: "numeric", month: "long" })} at ${before.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`,
    );
  });

  it("can be opened while it is being saved, and says before a deletion what is gone with it", async () => {
    all.phones = [phone({ state: "saving", keeps_data: true, data })];
    await show();
    expect(status()).toBe("Paused, and being saved");
    expect(within(card()).getByRole("button", { name: "Open" })).toBeEnabled();
    expect(within(card()).queryByRole("button", { name: "Pause" })).toBeNull();
    await press("Delete");
    expect(screen.getByText(/After that it is gone for good, with its app and all that is saved in it\./)).toBeInTheDocument();
  });

  it.each<[Partial<Phone>, string]>([
    [{}, "Paused"],
    [{ last: { at: "2026-12-26T00:00:00Z", reason: "ended_by_visitor" } }, "Paused"],
    [{ last: { at: "2026-12-26T00:00:00Z", reason: "device_lost" } }, "Paused. The machine stopped responding."],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "device_lost" } }, "Paused. The machine stopped responding."],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "no_credit" } }, "Paused, and being saved"],
    [{ state: "saving", last: { at: "2026-12-26T00:00:00Z", reason: "paused", away: true } }, "Paused"],
    [{ last: { at: "2026-12-26T00:00:00Z", reason: "a_new_word" } }, "Paused. Your phone has stopped."],
    [{ state: "running", opening: { ...running, state: "waiting" } }, "Waiting for a free machine"],
    [{ state: "running", opening: { ...running, state: "starting" } }, "Starting"],
    [{ state: "running", opening: { ...running, picture_at: new Date(Date.now() - 12.5 * 60_000).toISOString() } }, "Running for 12 minutes"],
  ])("says how it is: %j", async (part, words) => {
    all.phones = [phone(part)];
    await show();
    expect(status()).toBe(words);
  });

  it.each<[string, Phones["credit"], string]>([
    ["none", money(0), "Paused. Your tokens are used up."],
    ["less than a minute", money(0.3), "Paused. Your tokens are used up."],
    ["nobody knows it", undefined, "Paused. Your tokens are used up."],
    ["bought again", money(50), "Paused"],
    ["some that are held", money(5, 0), "Paused"],
  ])("says that the tokens are used up only as long as they are: %s", async (_, credit, words) => {
    all.phones = [phone({ last: { at: "2026-12-26T00:00:00Z", reason: "no_credit" } })];
    all.credit = credit;
    await show();
    expect(status()).toBe(words);
  });

  it("opens in a window of its own, which starts it at once", async () => {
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
    await press("Open");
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
    await press("Open");
    expect(own.location.replace).not.toHaveBeenCalled();
    expect(own.focus).toHaveBeenCalledTimes(2);
    expect(stored.size).toBe(0);

    // The window is there, and the phone has ended in it meanwhile.
    cleanup();
    all.phones = [phone()];
    await show();
    await press("Open");
    expect(own.location.replace).toHaveBeenCalledOnce();
  });

  it("is paused, and the page says so", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    await show();
    await press("Pause");
    expect(calls("POST")).toEqual([[`/${ONE}/pause`, undefined]]);
    await waitFor(() => expect(status()).toBe("Paused"));
    expect(within(card()).queryByRole("button", { name: "Pause" })).toBeNull();
    expect(localStorage.getItem("iogrid-phone-pauses")).toBe(ONE); // for the window that shows it
  });

  it("asks before it closes a temporary phone, and says that it is gone", async () => {
    all.phones = [phone({ stays: false, state: "running", opening: running })];
    await show();
    await press("Pause");
    expect(calls("POST")).toEqual([]);
    const question = within(card()).getByRole("dialog", { name: "Pause “Shop”?" });
    expect(question).toHaveTextContent("It is temporary, so it goes for good. Its app is still here.");
    await press("Keep it open");
    expect(calls("POST")).toEqual([]);
    await press("Pause");
    fetched.mockImplementationOnce(async () => {
      all.phones = []; // the service keeps no temporary phone that is closed
      return new Response(null, { status: 204 });
    });
    await press("Pause it");
    await waitFor(() => expect(screen.queryByRole("article", { name: "Shop" })).toBeNull());
    expect(screen.getByText("“Shop” was temporary and is gone. Its app is still here.")).toHaveAttribute("role", "status");
  });

  it("does not say that a temporary phone is gone when it is not", async () => {
    all.phones = [phone({ stays: false, state: "running", opening: running })];
    refused[`POST /${ONE}/pause`] = [503, "busy"];
    await show();
    await press("Pause");
    await press("Pause it");
    expect(within(card()).getByRole("alert")).toHaveTextContent("Too much is going on");
    expect(screen.queryByText(/is gone/)).toBeNull();
  });

  it("says why it was not paused", async () => {
    all.phones = [phone({ state: "running", opening: running })];
    refused[`POST /${ONE}/pause`] = [503, "busy"];
    await show();
    await press("Pause");
    expect(within(card()).getByRole("alert")).toHaveTextContent("Too much is going on");
    expect(status()).toBe("Running");
  });

  it("gets another name", async () => {
    await show();
    await press("Rename");
    const field = screen.getByLabelText("Name of the phone");
    expect(field).toHaveValue("Shop");
    fireEvent.change(field, { target: { value: " For Ada " } });
    await press("Save");
    expect(calls("PATCH")).toEqual([[`/${ONE}`, { name: "For Ada" }]]);
    await waitFor(() => expect(card("For Ada")).toBeVisible());
    // Nothing changed, nothing asked.
    await press("Rename");
    await press("Save");
    expect(calls("PATCH")).toHaveLength(1);
    expect(screen.queryByLabelText("Name of the phone")).toBeNull();
  });

  it("is deleted only after a question, and comes back", async () => {
    all.phones.push(phone({ id: TWO, name: "Other" }));
    await show();
    await press("Delete", card());
    expect(calls("DELETE")).toEqual([]);
    expect(within(card()).getByRole("dialog")).toHaveTextContent("You can bring it back for 7 days.");
    await press("Keep it", card());
    expect(calls("DELETE")).toEqual([]);
    await press("Delete", card());
    await press("Delete it", card());
    expect(calls("DELETE")).toEqual([[`/${ONE}`, undefined]]);
    await waitFor(() => expect(screen.queryByRole("article", { name: "Shop" })).toBeNull());
    expect(screen.getByRole("heading", { name: "Deleted" })).toBeVisible();
    expect(screen.getByText(/You can bring it back until/)).toBeVisible();
    await press("Bring back Shop");
    await waitFor(() => expect(card()).toBeVisible());
    expect(screen.queryByRole("heading", { name: "Deleted" })).toBeNull();
  });
});

describe("the apps of a phone", () => {
  beforeEach(() => {
    all.whole = ["android"];
    all.phones = [phone({ name: "For Ada", apps: [SHOP, NOTES] })];
  });
  const its = () => within(card("For Ada"));
  const rows = () => within(its().getByRole("list", { name: "Apps of For Ada" })).getAllByRole("listitem").map((li) => li.querySelector("span span")!.textContent);

  it("stand on its card, and the title does not name one of them", async () => {
    await show();
    expect(rows()).toEqual(["Shop", "Notes"]);
    expect(its().getByText("Android")).toBeVisible();
    expect(its().queryByText(/with Shop/)).toBeNull();
  });

  it("are not there while a phone has one app and nothing else", async () => {
    all.whole = ["ios"];
    await show();
    expect(its().getByText("Android with Shop")).toBeVisible();
    expect(its().queryByRole("list")).toBeNull();
    expect(its().queryByRole("button", { name: "Add an app" })).toBeNull();
  });

  it("are not there on a temporary phone: it has no next opening", async () => {
    all.phones[0]!.stays = false;
    await show();
    expect(its().getByText("Android with Shop, temporary")).toBeVisible();
    expect(its().queryByRole("list")).toBeNull();
    expect(its().queryByRole("button", { name: "Add an app" })).toBeNull();
  });

  it("get one more from his device, and he sees how far it is", async () => {
    await show();
    await press("Add an app", card("For Ada"));
    expect(its().getByText("An Android app (.apk).")).toBeVisible();
    expect(its().queryByText(/Your phone is open/)).toBeNull();
    await press("Add it");
    expect(its().getByRole("alert")).toHaveTextContent("Choose an app first.");
    await choose(new File(["an app"], "Cinema.apk"));
    await press("Add it");
    const x = await upload();
    await x.at(0.5);
    expect(its().getByRole("progressbar", { name: "Sending the app" })).toHaveAttribute("aria-valuenow", "50");
    expect(its().getByRole("button", { name: "Open" }), "the phone is not held up by it").toBeEnabled();
    await x.answers(201, { ...SENT, artifact: "Cinema.apk" });
    expect(calls("POST").at(-1)).toEqual([`/${ONE}/apps`, { build_id: SENT.build_id, artifact: "Cinema.apk" }]);
    await waitFor(() => expect(rows()).toEqual(["Shop", "Notes", "Cinema"]));
    expect(its().getByText("“Cinema” is added. It is there the next time you open the phone.")).toBeVisible();
    expect(its().getByRole("button", { name: "Add an app" }), "the keyboard is where he was").toHaveFocus();
    expect(its().queryByLabelText("File with the app")).toBeNull();
  });

  describe("the line that one is there the next time", () => {
    const line = () => its().queryByText("“Cinema” is added. It is there the next time you open the phone.");
    const adds = async () => {
      await show();
      await press("Add an app", card("For Ada"));
      await choose(new File(["an app"], "Cinema.apk"));
      await press("Add it");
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
    await show();
    await press("Add an app", card("For Ada"));
    fireEvent.click(await its().findByLabelText("An app that is here already"));
    expect(within(its().getByLabelText("App")).getAllByRole("option").map((o) => o.textContent)).toEqual([expect.stringMatching(/^Cinema.apk, from your device on /)]);
    await press("Add it");
    expect(calls("POST")).toEqual([[`/${ONE}/apps`, { build_id: here, artifact: "Cinema.apk" }]]);
  });

  it("says why one is not taken, and does not send the file twice", async () => {
    refused[`POST /${ONE}/apps`] = [409, "too_many_apps"];
    await show();
    await press("Add an app", card("For Ada"));
    await choose(new File(["an app"], "Cinema.apk"));
    await press("Add it");
    await (await upload()).answers(201, SENT);
    expect(await its().findByRole("alert")).toHaveTextContent("This phone is full: it can have 20 apps. Remove one first.");
    await press("Add it");
    await waitFor(() => expect(rows()).toHaveLength(3));
    expect(Upload.all).toHaveLength(1);
  });

  it("are removed after a question", async () => {
    await show();
    await press("Remove Notes");
    const asks = screen.getByRole("dialog", { name: "Remove “Notes”?" });
    expect(asks).toHaveTextContent("It goes from this phone, with all that is saved in it.");
    expect(asks).not.toHaveTextContent("The phone is open");
    await press("Keep it", asks);
    expect(calls("DELETE")).toEqual([]);
    await press("Remove Notes");
    await press("Remove it", screen.getByRole("dialog", { name: "Remove “Notes”?" }));
    expect(calls("DELETE")).toEqual([[`/${ONE}/apps/${NOTES.id}`, undefined]]);
    await waitFor(() => expect(rows()).toEqual(["Shop"]));
    expect(its().queryByRole("button", { name: /^Remove/ }), "a phone has one app at least").toBeNull();
    expect(its().getByRole("button", { name: "Add an app" }), "the keys go on from here").toHaveFocus();
  });

  it("says why one was not removed", async () => {
    refused[`DELETE /${ONE}/apps/${SHOP.id}`] = [409, "last_app"]; // another window has removed the other one
    await show();
    await press("Remove Shop");
    await press("Remove it", screen.getByRole("dialog", { name: "Remove “Shop”?" }));
    expect(await its().findByRole("alert")).toHaveTextContent("It is the only app of this phone. Add another one first, or delete the phone.");
  });

  it("says of an open phone that the change is there the next time, and which app was not installed", async () => {
    Object.assign(all.phones[0]!, { state: "running", opening: running, apps: [{ ...SHOP, not_installed: true }, { ...NOTES, waits: true, not_installed: true }] });
    await show();
    expect(its().getByText(/^It could not be installed the last time\. Nothing that is saved in it is lost, and we try again each time you open the phone\. .* signed with another key than the version before: add another version of it\.$/)).toBeVisible();
    expect(its().getByText("There the next time you open the phone.")).toBeVisible();
    await press("Add an app", card("For Ada"));
    expect(its().getByText(/^Your phone is open\. The app is there the next time you open it\./)).toBeVisible();
    await press("Cancel", card("For Ada"));
    expect(its().getByRole("button", { name: "Add an app" })).toHaveFocus();
    await press("Remove Shop");
    expect(screen.getByRole("dialog", { name: "Remove “Shop”?" })).toHaveTextContent("The phone is open now: it is gone the next time you open it.");
  });

  it("go with the phone, and the question before that says so", async () => {
    await show();
    await press("Delete", card("For Ada"));
    expect(screen.getByRole("dialog", { name: "Delete “For Ada”?" })).toHaveTextContent("After that it is gone for good, with its apps.");
  });

  it("are promised to whoever makes a phone", async () => {
    all.phones = [];
    await show();
    expect(screen.getByRole("group", { name: "Which app shall it have first?" })).toBeVisible();
    expect(screen.getByText("You can add more apps to a phone that stays. A minute costs the same with all of them.")).toBeVisible();
    expect(screen.getByLabelText(/^Name/)).toHaveAttribute("placeholder", "My Android phone");
    cleanup();
    all.whole = [];
    await show();
    expect(screen.getByRole("group", { name: "Which app shall it have?" })).toBeVisible();
    expect(screen.getByLabelText(/^Name/)).toHaveAttribute("placeholder", "As the app");
    expect(screen.queryByText(/more apps/)).toBeNull();
  });

  it.each([
    ["android", "You can add more apps to an Android phone that stays. A minute costs the same with all of them. An iPhone has this one app and nothing else."],
    ["ios", "You can add more apps to an iPhone that stays. A minute costs the same with all of them. An Android phone has this one app and nothing else."],
  ] as const)("are promised for the kind that takes them, when he can have both: %s", async (kind, says) => {
    Object.assign(all, { phones: [], platforms: ["android", "ios"], whole: [kind] });
    await show();
    expect(screen.getByRole("group", { name: "Which app shall it have?" })).toBeVisible();
    expect(screen.getByText(says)).toBeVisible();
    expect(screen.getByLabelText(/^Name/), "it depends on the app").not.toHaveAttribute("placeholder");
    cleanup();
    all.whole = ["android", "ios"];
    await show();
    expect(screen.getByText("You can add more apps to a phone that stays. A minute costs the same with all of them.")).toBeVisible();
    expect(screen.getByLabelText(/^Name/)).not.toHaveAttribute("placeholder");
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
    expect(together(open.slice(1), money(0.5))?.text).toBe("Two phones are open: together 1 GRID a minute. You have no tokens for phones left.");
    expect(together(open.slice(2), money(100))).toBeUndefined();
    expect(together(open, undefined)).toBeUndefined();
    expect(together(open, { ...money(100), prices_per_minute: {} })).toBeUndefined();
  });
});

describe("an app whose file is gone", () => {
  const having = (...apps: string[]) => phone({ whole: true, apps: apps.map((app) => ({ id: app, app, build_id: app, artifact: "a.apk" })) });
  const says = (...apps: string[]) => stopped("app_gone", having(...apps));

  it("can be added again, and removed when it is not the only one", () => {
    expect(says("Shop", "Notes")).toMatchObject({ title: "One of its apps is missing.", text: expect.stringMatching(/Add it there again, .* Or remove it: you do not need a new phone\.$/) });
    expect(says("Shop")).toMatchObject({ title: "Its app is missing.", text: expect.stringMatching(/Add the app again on the page with all your phones, .*You do not need a new phone\.$/) });
    expect(says("Shop").text).not.toMatch(/remove/);
  });

  it.each([["Shop"], ["Shop", "Notes"]])("cannot be added while its phone takes none: %s", (...apps) => {
    const { text } = stopped("app_gone", { ...having(...apps), whole: false });
    expect(text).toMatch(/This phone takes no app at the moment, so make a new one with yours\. What is saved in this one stays\.$/);
    expect(text).not.toMatch(/again|remove|card/);
  });

  it("is named by the phone itself too, and on its card", () => {
    const one = phone({ apps: [{ id: "a", app: "Shop", build_id: "b", artifact: "a.apk" }], last: { at: "2026-12-26T10:00:00Z", reason: "app_gone" } });
    expect(ownerOf(one).ended({ reason: "app_gone" }).title).toBe("Its app is missing.");
    expect(noLonger({ ...one, state: "paused" }).title).toBe("Its app is missing.");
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
    expect(new Set(codes).size).toBe(41);
    expect(codes.filter((c) => why(new ApiError(422, c, "")) === unknown)).toEqual([]);
  });

  it("each reason with which a phone stops has its sentence", () => {
    // No limit and no visitor ends a phone that has an owner, and its link never ends.
    const others = ["idle", "time_over", "link_ended", "interrupted"];
    const reasons = all("demos/demos.go", /\bReason = "([a-z_]+)"/g).filter((r) => !others.includes(r));
    expect(reasons).toContain("paused");
    expect(reasons.filter((r) => stopped(r).title === stopped("a_new_word").title)).toEqual([]);
  });
});

describe("the page", () => {
  it("does not say that there are no phones when it does not know", async () => {
    refused["GET /"] = [502, "bff_unreachable"];
    await show();
    expect(screen.getByRole("alert")).toHaveTextContent("Your phones cannot be shown right now. They are not lost.");
    expect(screen.queryByRole("heading", { name: "New phone" })).toBeNull();
    await press("Try again");
    await waitFor(() => expect(card()).toBeVisible());
  });

  it("keeps what it has when the service does not answer for a while, and says so", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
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
