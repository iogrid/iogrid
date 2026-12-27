/** Somebody shows his app to others: the link, once, and what came of it. With a made-up service; web/tests has the real one. */
import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { MyPhones } from "@/components/phones/my-phones";
import { ShowApp } from "@/components/phones/show";
import { Said } from "@/design";
import { opened, standing, type ShownLink } from "@/lib/links";
import type { Phone, PhoneApp, Phones } from "@/lib/phones";

import { settles } from "./settles";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const [SHOP, NOTES, LINK, VISIT] = ["c", "d", "a", "b"].map((c) => c.repeat(32)) as [string, string, string, string];
const URL_ONCE = "https://site.example/demo#the-secret-of-this-link";
const LINKS = "/api/v1/customer/links";
const grid = (n: number) => String(Math.round(n * 1_000_000_000));

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }), NOT_YOURS: "" }));
const router = { push: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router, usePathname: () => "/show" }));
vi.mock("@/lib/wallet", () => ({ useWallet: () => ({ again: vi.fn() }) }));
const render = (page: React.ReactNode) => draw(<Said>{page}</Said>);

const phone = (part: Partial<Phone> = {}): Phone => ({
  id: "e".repeat(32),
  name: "Sam",
  app: "Shop",
  platform: "android",
  stays: true,
  state: "paused",
  apps: [{ id: "f".repeat(32), app: "Shop", build_id: SHOP, artifact: "Shop.apk" }],
  ...part,
});
const link = (part: Partial<ShownLink> = {}): ShownLink => ({
  id: LINK,
  app: "Shop",
  platform: "android",
  build_id: SHOP,
  artifact: "Shop.apk",
  created_at: new Date().toISOString(),
  visits: 0,
  minutes: 0,
  amount: "0",
  ...part,
});

let all: Phones;
let apps: PhoneApp[];
let links: ShownLink[];
let refused: Record<string, [number, string]>;
let asked: { call: string; body?: Record<string, unknown> }[];

const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname, searchParams } = new URL(url, "http://localhost");
  const call = `${init.method ?? "GET"} ${pathname}`;
  const body = init.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : undefined;
  asked.push({ call, body });
  expect(body?.workspace_id ?? searchParams.get("workspace_id"), "each call says for which workspace").toBe(WORKSPACE);
  const no = refused[call];
  if (no) return Response.json({ error: no[1], message: "in words for a developer" }, { status: no[0] });
  switch (call) {
    case "GET /api/v1/customer/phones":
      return Response.json(all);
    case "GET /api/v1/customer/phones/apps":
      return Response.json({ apps, most_bytes: 1000 });
    case `GET ${LINKS}`:
      return Response.json({ links, counted_days: 90 });
    case `POST ${LINKS}`:
      return Response.json({ id: LINK, url: URL_ONCE, app: "Shop" }, { status: 201 });
    default:
      return new Response(null, { status: 204 });
  }
});
const sent = (call: string) => asked.filter((a) => a.call === call);

const button = (name: string | RegExp, inside: HTMLElement = document.body) => within(inside).getByRole("button", { name });
const press = async (name: string | RegExp, inside?: HTMLElement) => {
  await settles(button(name, inside));
  await act(async () => void fireEvent.click(button(name, inside)));
};
const copied = vi.fn();

beforeEach(() => {
  all = {
    phones: [phone()],
    platforms: ["android"],
    credit: { balance: grid(40), available: grid(40), frozen: false, prices_per_minute: { android: grid(0.5), ios: grid(0.5) } },
  };
  apps = [];
  links = [];
  refused = {};
  asked = [];
  copied.mockReset().mockResolvedValue(undefined);
  router.replace.mockReset();
  sessionStorage.clear();
  localStorage.clear();
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: copied } });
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
  Reflect.deleteProperty(navigator, "share");
  vi.unstubAllGlobals();
});

describe("the page that makes a link", () => {
  it("makes one without an end in one press, and says before what it costs", async () => {
    render(<ShowApp app={{ build_id: SHOP, artifact: "Shop.apk" }} />);
    await screen.findByRole("heading", { level: 1, name: "Show Shop to others" });
    expect(screen.getByRole("radio", { name: /As long as they like/ })).toBeChecked();
    const says = document.querySelector("form")!;
    expect(says).toHaveTextContent("You pay 0.5 GRID for each minute that they have it open");
    expect(says).toHaveTextContent("Their minutes are paid from your balance, 0.5 GRID each. If they only close the page, it stays open and goes on costing.");
    expect(says).toHaveTextContent("You have 40 GRID");
    await press("Make the link");
    expect(sent(`POST ${LINKS}`).map((a) => a.body)).toEqual([{ workspace_id: WORKSPACE, build_id: SHOP, artifact: "Shop.apk" }]);
    expect(await screen.findByRole("heading", { level: 1, name: "Send this link." })).toHaveFocus();
    expect(screen.getByRole("main"), "on a mobile the second press of a double one meets no bar").toHaveClass("has-decide");
  });

  it("keeps to the limits that he sets, and says what they cost at most", async () => {
    render(<ShowApp app={{ build_id: SHOP }} />);
    fireEvent.click(await screen.findByRole("radio", { name: /With a limit/ }));
    const says = document.querySelector("form")!;
    expect(says).toHaveTextContent("You pay at most 25 GRID");
    fireEvent.click(button("Less times"));
    fireEvent.click(button("More minutes"));
    expect(says).toHaveTextContent("You pay at most 30 GRID");
    expect(says).toHaveTextContent("it stays open and goes on costing, until the 15 minutes are over");
    fireEvent.change(screen.getByLabelText("How long does the link work?"), { target: { value: "7" } });
    await press("Make the link");
    const body = sent(`POST ${LINKS}`)[0]!.body!;
    expect(body).toMatchObject({ starts: 4, max_minutes: 15 });
    expect(Date.parse(body.expires_at as string) - Date.now()).toBeGreaterThan(6.9 * 24 * 60 * 60_000);
  });

  it("opens on the size of phone that is taken, and says which one later", async () => {
    all.sizes = { android: ["small", "normal", "large", "tablet"] };
    render(<ShowApp app={{ build_id: SHOP, artifact: "Shop.apk" }} />);
    const choice = within(await screen.findByRole("group", { name: "On how large a phone?" }));
    expect(choice.getByRole("radio", { name: "Normal" })).toBeChecked();
    expect(document.querySelector(".ticket")).toHaveTextContent("On an Android, in the browser");
    fireEvent.click(choice.getByRole("radio", { name: "Tablet" }));
    expect(document.querySelector(".ticket")).toHaveTextContent("On an Android tablet, in the browser");
    await press("Make the link");
    expect(sent(`POST ${LINKS}`).map((a) => a.body)).toEqual([{ workspace_id: WORKSPACE, build_id: SHOP, artifact: "Shop.apk", size: "tablet" }]);
    await screen.findByRole("heading", { level: 1, name: "Send this link." });
    expect(document.querySelector(".ticket")).toHaveTextContent("On an Android tablet, in the browser");
    expect(standing(link({ size: "tablet" }))).toContain("It opens on a tablet.");
    expect(standing(link({ size: "normal" }))).not.toContain("It opens on");
  });

  it("shows the address once: to copy, to send, and nowhere else", async () => {
    const shared = vi.fn().mockRejectedValue(new DOMException("closed", "AbortError"));
    Object.defineProperty(navigator, "share", { configurable: true, value: shared });
    const before = window.location.href;
    render(<ShowApp app={{ build_id: SHOP }} />);
    await screen.findByRole("heading", { level: 1, name: "Show Shop to others" });
    await press("Make the link");
    await screen.findByText("site.example/demo#the-secret-of-this-link");
    expect(screen.getByText(/we show it only once/)).toBeVisible();
    await press("Send");
    expect(shared).toHaveBeenCalledWith({ title: "Shop", url: URL_ONCE });
    expect(copied, "he has only closed the sheet of his device").not.toHaveBeenCalled();
    await press("Copy");
    expect(copied).toHaveBeenCalledWith(URL_ONCE);
    expect(button("Copied")).toBeVisible();
    expect(window.location.href).toBe(before);
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain("the-secret");
    expect(screen.getByRole("link", { name: "See what they see" })).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("gives the address to mark where the browser does not copy", async () => {
    copied.mockRejectedValue(new DOMException("no", "NotAllowedError"));
    render(<ShowApp app={{ build_id: SHOP }} />);
    await screen.findByRole("heading", { level: 1, name: "Show Shop to others" });
    await press("Make the link");
    await press("Copy");
    expect(await screen.findByLabelText("The link")).toHaveValue(URL_ONCE);
    expect(screen.getByText(/Your browser did not copy it/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Send" }), "this browser sends nothing").toBeNull();
  });

  it("does not lose the address when the phones go meanwhile", async () => {
    render(<ShowApp app={{ build_id: SHOP }} />);
    await screen.findByRole("heading", { level: 1, name: "Show Shop to others" });
    await press("Make the link");
    all = { phones: [], platforms: [] };
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(screen.getByText("site.example/demo#the-secret-of-this-link")).toBeVisible();
  });

  it("says at the button why there is no link", async () => {
    refused[`POST ${LINKS}`] = [409, "too_many_links"];
    render(<ShowApp app={{ build_id: SHOP }} />);
    await screen.findByRole("heading", { level: 1, name: "Show Shop to others" });
    await press("Make the link");
    expect(await screen.findByRole("alert")).toHaveTextContent("There are as many links to this app as there can be. End one of them first.");
    refused[`POST ${LINKS}`] = [403, "owner_or_admin_only"];
    await press("Make the link");
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Only an owner or an admin of the team can do this."));
  });

  it("asks which app, with what is on a phone, what was shown and what is only here", async () => {
    links = [link({ build_id: NOTES, artifact: "Notes.apk", app: "Notes" })];
    apps = [
      { build_id: SHOP, artifact: "Shop.apk", platform: "android", built_at: "2026-12-20T10:00:00Z" },
      { build_id: "9".repeat(32), artifact: "Cinema.apk", platform: "android", built_at: "2026-12-20T10:00:00Z", sent: true },
      { build_id: "8".repeat(32), artifact: "Cinema.app.zip", platform: "ios", built_at: "2026-12-20T10:00:00Z" },
    ];
    render(<ShowApp />);
    const list = await screen.findByRole("list", { name: "Which app?" });
    expect(within(list).getAllByRole("listitem").map((li) => li.querySelector(".w")!.textContent)).toEqual([
      "ShopOn Sam",
      "NotesShown to others already",
      expect.stringMatching(/^CinemaBrought on .*20.*, for Android$/),
    ]);
    await press("Show this one Notes");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Show Notes to others");
    fireEvent.click(button("Make the link"));
    expect(sent(`POST ${LINKS}`), "the second press of a double one makes nothing").toHaveLength(0);
    await press("Another app");
    expect(screen.getByRole("list", { name: "Which app?" })).toBeVisible();
  });

  it("says so when the app is not here any more, when there is none, and when there are no GRID", async () => {
    const { unmount } = render(<ShowApp app={{ build_id: "7".repeat(32) }} />);
    expect(await screen.findByText("That app is not here any more. Take another one.")).toBeVisible();
    unmount();
    all.credit = { ...all.credit!, balance: "0", available: "0" };
    const second = render(<ShowApp app={{ build_id: SHOP }} />);
    expect(await screen.findByText("You have no GRID for this now.")).toBeVisible();
    expect(screen.getByRole("link", { name: "Buy GRID" })).toHaveAttribute("href", `/balance?workspace=${WORKSPACE}`);
    second.unmount();
    all.phones = [];
    render(<ShowApp />);
    expect(await screen.findByRole("link", { name: "Make a phone" })).toHaveAttribute("href", `/phones/new?workspace=${WORKSPACE}`);
  });
});

describe("shown to others", () => {
  it("leads there from each app, and says nothing while there is no link", async () => {
    render(<MyPhones />);
    expect(await screen.findByRole("link", { name: "Show it to others Shop" })).toHaveAttribute("href", `/show/${SHOP}?file=Shop.apk&workspace=${WORKSPACE}`);
    expect(screen.queryByRole("heading", { name: "Shown to others" })).toBeNull();
  });

  it("has each link with what it cost, and ends it after a question", async () => {
    links = [link({ visits: 3, minutes: 24, amount: grid(12) })];
    render(<MyPhones />);
    const list = await screen.findByRole("list", { name: "Shown to others" });
    expect(list).toHaveTextContent("Shop, opened 3 times24 minutes, 12 GRID. The link works until you end it.");
    expect(within(list).getByRole("link", { name: "Make a new link to Shop" })).toHaveAttribute("href", `/show/${SHOP}?file=Shop.apk&workspace=${WORKSPACE}`);
    fireEvent.click(button("End it the link to Shop"));
    const sheet = screen.getByRole("dialog", { name: "End the link to Shop?" });
    fireEvent.click(button("End the link", sheet));
    expect(sent(`DELETE ${LINKS}/${LINK}`), "a double press is no answer").toHaveLength(0);
    links = [];
    await press("End the link", sheet);
    expect(sent(`DELETE ${LINKS}/${LINK}`)).toHaveLength(1);
    expect(await screen.findByText("The link to Shop is ended.")).toBeVisible();
    await waitFor(() => expect(screen.queryByRole("list", { name: "Shown to others" })).toBeNull());
  });

  it("closes only the phone that somebody has open, and leaves the link", async () => {
    links = [link({ visits: 1, minutes: 2, amount: grid(1), open: { id: VISIT, since: new Date().toISOString() } })];
    render(<MyPhones />);
    await screen.findByRole("list", { name: "Shown to others" });
    fireEvent.click(button("End it the link to Shop"));
    await press("Close it there", screen.getByRole("dialog", { name: "Somebody has Shop open." }));
    expect(sent(`DELETE ${LINKS}/${LINK}/visits/${VISIT}`)).toHaveLength(1);
    expect(sent(`DELETE ${LINKS}/${LINK}`)).toHaveLength(0);
    expect(await screen.findByText("Shop is closed there. The link still works.")).toBeVisible();
  });

  it("says when that did not work", async () => {
    links = [link()];
    refused[`DELETE ${LINKS}/${LINK}`] = [403, "owner_or_admin_only"];
    render(<MyPhones />);
    await screen.findByRole("list", { name: "Shown to others" });
    fireEvent.click(button("End it the link to Shop"));
    await press("End the link", screen.getByRole("dialog"));
    expect(await screen.findByText(/The link is not ended\. Only an owner or an admin/)).toBeVisible();
  });

  it("stays on the page of the phones for somebody who only has links, and takes a link off that is over", async () => {
    all.phones = [];
    links = [link({ over: "app_does_not_start" })];
    render(<MyPhones />);
    const list = await screen.findByRole("list", { name: "Shown to others" });
    expect(router.replace).not.toHaveBeenCalled();
    expect(list).toHaveTextContent("The app did not start three times in a row, so the link has ended.");
    await press("Take it off the list Shop", list);
    expect(sent(`DELETE ${LINKS}/${LINK}`)).toHaveLength(1);
  });

  it("takes one link off with a double press, not two", async () => {
    links = [link({ over: "link_used_up" }), link({ id: VISIT, app: "Notes", over: "link_used_up" })];
    render(<MyPhones />);
    const list = await screen.findByRole("list", { name: "Shown to others" });
    links = [links[1]!];
    await press("Take it off the list Shop", list);
    await waitFor(() => expect(within(list).getAllByRole("listitem")).toHaveLength(1));
    fireEvent.click(button("Take it off the list Notes", list));
    expect(sent(`DELETE ${LINKS}/${VISIT}`)).toHaveLength(0);
    await press("Take it off the list Notes", list);
    expect(sent(`DELETE ${LINKS}/${VISIT}`)).toHaveLength(1);
  });

  it("does not take a list that did not come for an empty one", async () => {
    refused[`GET ${LINKS}`] = [503, "unavailable"];
    render(<MyPhones />);
    expect(await screen.findByText("These links cannot be shown right now. They go on working.")).toBeVisible();
    expect(screen.getByRole("heading", { level: 1, name: "My phone" })).toBeVisible();
  });
});

describe("the words of a link", () => {
  const now = Date.now();
  it.each([
    [{}, "Shop, not opened yet"],
    [{ created_at: new Date(now - 91 * 86_400_000).toISOString() }, "Shop, not opened in the last 90 days"],
    [{ visits: 1 }, "Shop, opened once"],
    [{ visits: 4, created_at: new Date(now - 91 * 86_400_000).toISOString() }, "Shop, opened 4 times in the last 90 days"],
  ])("how often: %o", (part, words) => expect(opened(link(part), 90, now)).toBe(words));
  it.each([
    [{}, "The link works until you end it."],
    [{ visits: 2 }, "It has cost you nothing. The link works until you end it."],
    [{ starts_left: 1, max_minutes: 10 }, "It can be opened once more. At most 10 minutes each time."],
    [{ expires_at: "2027-01-03T10:00:00Z", starts_left: 4 }, /^The link works until (January 3|3 January)\. It can be opened 4 more times\.$/],
    [{ open: { id: VISIT } }, "It opens for somebody right now. The link works until you end it."],
    [{ over: "link_used_up", visits: 1, minutes: 1, amount: grid(0.5), open: { id: VISIT, since: "2026-12-20T10:00:00Z" } }, /^1 minute, 0\.5 GRID\. Somebody opened it on .* and has it open now\. It was opened as often as you allowed\.$/],
    [{ over: "something_new" }, "It opens nothing any more."],
  ])("how it stands: %o", (part, words) => {
    const [says, made] = standing(link(part)).split(" Made ") as [string, string];
    if (typeof words === "string") expect(says).toBe(words);
    else expect(says).toMatch(words);
    expect(made).toMatch(/^at \d.*\d.*\.$/);
  });
});
