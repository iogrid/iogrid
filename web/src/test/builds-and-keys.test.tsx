/** What the tools have ordered, and the keys. With a made-up service; web/tests has the real one. */
import { readFileSync } from "node:fs";
import path from "node:path";

import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Builds } from "@/components/builds/builds";
import { NewPhone } from "@/components/phones/new-phone";
import { Said } from "@/design";
import { became, ordered, titleOf, type Ordered } from "@/lib/builds";
import type { PhoneApp } from "@/lib/phones";

import { settles } from "./settles";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const KEY = "9a2b0000-0000-4000-8000-000000000002";
const NOTES = "d".repeat(32);
const GUIDES = ["Guide for iPhone apps", "Guide for Android apps"];

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }), useWorkspaceLink: () => (href: string) => href, NOT_YOURS: "" }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn(), replace: vi.fn() }), usePathname: () => "/builds" }));
vi.mock("@/lib/wallet", () => ({ useWallet: () => ({ again: vi.fn(), macs: [] }) }));
const render = (page: React.ReactNode) => draw(<Said>{page}</Said>);

const build = (part: Partial<Ordered> = {}): Ordered => ({
  id: NOTES,
  platform: "android",
  name: "notes",
  git_ref: "main",
  status: "succeeded",
  submitted_at: "2026-12-20T10:00:00Z",
  started_at: "2026-12-20T10:01:00Z",
  finished_at: "2026-12-20T10:12:30Z",
  results: ["Notes.apk"],
  ...part,
});
const app: PhoneApp = { build_id: NOTES, artifact: "Notes.apk", platform: "android", built_at: "2026-12-20T10:12:00Z" };

const key = (label: string) => ({ id: KEY, workspace_id: WORKSPACE, label, prefix: "iog_…-key", created_at: "2026-12-27T10:00:00Z" });

let builds: Ordered[];
// As in handlers/apikeys.go of gateway-bff.
let keys: { id: string; workspace_id: string; label: string; prefix: string; scope?: string; daily_limit?: string; created_at: string }[];
let refused: Record<string, [number, string]>;
let asked: { call: string; body?: unknown }[];

const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname } = new URL(url, "http://localhost");
  const call = `${init.method ?? "GET"} ${pathname.replace("/api/v1/customer", "")}`;
  const body = init.body ? JSON.parse(String(init.body)) : undefined;
  asked.push({ call, body });
  const no = refused[call];
  if (no) return Response.json({ error: no[1], message: "in words for a developer" }, { status: no[0] });
  switch (call) {
    case "GET /builds":
      return Response.json({ builds });
    case "GET /api-keys":
      return Response.json({ keys });
    case "POST /api-keys": {
      const made = { ...key(body.label), scope: body.scope, daily_limit: body.daily_limit };
      keys = [...keys, made];
      return Response.json({ ...made, plaintext: "iog_ab-the-whole-key" }, { status: 201 });
    }
    case "GET /phones/apps":
      return Response.json({ apps: [app], most_bytes: 1000 });
    case "GET /phones":
      return Response.json({ phones: [], platforms: ["android", "ios"] });
    default:
      return new Response(null, { status: 204 });
  }
});
const sent = (call: string) => asked.filter((a) => a.call === call);
const button = (name: string, inside: HTMLElement = document.body) => within(inside).getByRole("button", { name });
const press = async (name: string, inside?: HTMLElement) => {
  await settles(button(name, inside));
  await act(async () => void fireEvent.click(button(name, inside)));
};

beforeEach(() => {
  builds = [];
  keys = [];
  refused = {};
  asked = [];
  localStorage.clear();
  sessionStorage.clear();
  vi.stubGlobal("fetch", fetched);
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: vi.fn().mockResolvedValue(undefined) } });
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
  vi.unstubAllGlobals();
});

describe("builds", () => {
  it("has each with what became of it, and what is done goes on a phone or to others", async () => {
    builds = [build(), build({ id: "e".repeat(32), platform: "ios", name: undefined, status: "failed", failure: "command", results: [] })];
    render(<Builds />);
    const list = await screen.findByRole("list", { name: "Builds" });
    const [first, second] = within(list).getAllByRole("listitem");
    expect(first).toHaveTextContent("notes for Android");
    expect(first).toHaveTextContent(/Done\. Its file stays here\. Ordered on .* from main, took 12 minutes\./);
    expect(second).toHaveTextContent("An app for iPhone");
    expect(second).toHaveTextContent("It did not work: its own command ended with a mistake.");
    expect(await within(first!).findByRole("link", { name: "Put it on a phone notes for Android" })).toHaveAttribute("href", `/phones/new?build=${NOTES}&file=Notes.apk&workspace=${WORKSPACE}`);
    expect(within(first!).getByRole("link", { name: "Show it to others notes for Android" })).toHaveAttribute("href", `/show/${NOTES}?file=Notes.apk&workspace=${WORKSPACE}`);
    // One that has not worked has only its page, with what its tests have filmed.
    expect(within(second!).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual([`/builds/${"e".repeat(32)}`]);
    expect(within(first!).getByRole("link", { name: "notes for Android" })).toHaveAttribute("href", `/builds/${NOTES}`);
  });

  it("shows the newest ten, and the others after a press", async () => {
    builds = Array.from({ length: 12 }, (_, i) => build({ id: i.toString(16).repeat(32), results: [] }));
    render(<Builds />);
    const list = await screen.findByRole("list", { name: "Builds" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(10);
    await press("Show the 2 before them");
    expect(within(list).getAllByRole("listitem")).toHaveLength(12);
  });

  it("does not take a list that did not come for an empty one", async () => {
    refused["GET /builds"] = [503, "unavailable"];
    refused["GET /api-keys"] = [503, "unavailable"];
    render(<Builds />);
    expect(await screen.findByText("Your builds cannot be shown right now. They are not lost.")).toBeVisible();
    expect(await screen.findByText("Your keys cannot be shown right now. They go on working, and we keep asking.")).toBeVisible();
    expect(screen.queryByText("None yet")).toBeNull();
    refused = {};
    await press("Try again");
    expect(await screen.findByText("None yet")).toBeVisible();
  });

  it("leads whoever has none yet to the guide for his tool, and nobody else", async () => {
    render(<Builds />);
    for (const name of GUIDES) {
      const way = await screen.findByRole("link", { name });
      const file = way.getAttribute("href")!.replace("https://github.com/iogrid/iogrid/blob/main/", "");
      // It is in this repository, and names this page for the key.
      expect(readFileSync(path.resolve(__dirname, "../../..", file), "utf8")).toContain("https://iogrid.org/builds");
    }
    cleanup();
    builds = [build()];
    render(<Builds />);
    expect(await screen.findByRole("list", { name: "Builds" })).toBeVisible();
    expect(screen.queryByRole("link", { name: GUIDES[0] })).toBeNull();
  });

  it("puts the app that he comes with on the new phone", async () => {
    render(<NewPhone from={{ build_id: NOTES, artifact: "Notes.apk" }} />);
    expect((await screen.findAllByText(/Notes/))[0]).toBeVisible();
    expect(screen.queryByText("Put your app on it first.")).toBeNull();
    await press("Open it");
    await waitFor(() => expect(sent("POST /phones")).toHaveLength(1));
    expect(sent("POST /phones")[0]!.body).toMatchObject({ build_id: NOTES, artifact: "Notes.apk" });
  });

  it.each([
    [{}, "Done. Its file stays here."],
    [{ results: ["a.apk", "b.txt"], expires_at: "2027-01-03T10:00:00Z" }, /^Done\. Its 2 files stay here until (January 3|3 January)\.$/],
    [{ results: [] }, "Done. No file of it is here any more."],
    [{ status: "queued" }, "It waits for a Mac."],
    [{ status: "queued", queue_position: 1 }, "It waits for a Mac."],
    [{ status: "queued", queue_position: 2 }, "It waits for a Mac, one build is before it."],
    [{ status: "queued", queue_position: 4 }, "It waits for a Mac, 3 builds are before it."],
    [
      { status: "queued", queue_position: 4, none_can: true, could_run: "a Mac with macOS 26 or newer", platform: "ios" as const },
      "No connected Mac can build it right now. A Mac with macOS 26 or newer can. It begins by itself when one is there, and costs nothing until then.",
    ],
    [{ status: "queued", none_can: true, platform: "android" as const }, "No connected computer can build it right now. It begins by itself when one is there, and costs nothing until then."],
    [{ status: "running" }, /^It is being built, since .*\.$/],
    [{ status: "awaiting_source" }, "It waits for its code."],
    [{ status: "cancelled", failure: "cancelled" }, "It was stopped."],
    [{ status: "timed_out", failure: "time_limit" }, "It did not work: it took longer than it may."],
    [{ status: "rejected" }, "It did not work: your tool says why."],
    [{ status: "something_new" }, "It is on its way."],
  ])("says what became of it: %o", (part, words) => {
    if (typeof words === "string") expect(became(build(part))).toBe(words);
    else expect(became(build(part))).toMatch(words);
  });
  it("calls it by its repository, else by its file", () => {
    expect(titleOf(build())).toBe("notes for Android");
    expect(titleOf(build({ name: undefined, platform: "ios", results: ["Shop.app.zip"] }))).toBe("Shop for iPhone");
    expect(titleOf(build({ name: undefined, results: [] }))).toBe("An app for Android");
    expect(ordered(build({ name: undefined, started_at: undefined }))).toMatch(/^Ordered on [^,]*\.$/);
  });
});

describe("keys", () => {
  it("offers nothing that is not open: no address through a home, and no line for its program", async () => {
    render(<Builds />);
    expect(await screen.findByText("No key yet")).toBeVisible();
    const [first, ...others] = screen.getAllByRole("radio");
    expect(first, "what can be used today").toHaveAccessibleName(/^Order builds/);
    expect(first).toBeChecked();
    expect(others.map((o) => o.closest("label")!.textContent)).toEqual(["The AI of ioGridNot open to everybody yet."]);
    expect(document.body).not.toHaveTextContent(/through a home|iogrid login/i);
    expect(screen.queryAllByRole("link").map((a) => a.getAttribute("href"))).not.toContain("/builds/addresses");
  });

  it("makes one, and shows it this one time", async () => {
    render(<Builds />);
    expect(await screen.findByText("No key yet")).toBeVisible();
    expect(screen.getByRole("button", { name: "Make a key" }), "the first step").not.toHaveClass("line");
    await press("Make a key");
    expect(sent("POST /api-keys")).toHaveLength(0);
    expect(screen.getByText("Give it a name first.")).toBeVisible();
    fireEvent.click(screen.getByRole("radio", { name: /^The AI of ioGrid/ }));
    fireEvent.change(screen.getByLabelText("What is the new key for?"), { target: { value: " my computer " } });
    await press("Make a key");
    expect(sent("POST /api-keys")[0]!.body).toEqual({ workspace_id: WORKSPACE, label: "my computer" });
    const once = await screen.findByRole("group", { name: "The key “my computer”" });
    expect(once).toHaveTextContent("iog_ab-the-whole-key");
    expect(within(once).queryByRole("link"), "the guides are for builds").toBeNull();
    await press("Copy", once);
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith("iog_ab-the-whole-key");
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain("the-whole-key");
    expect(await screen.findByRole("list", { name: "Keys" })).toHaveTextContent(/my computeriog_…-key, made on .*2026/);
    await press("I have it", once);
    expect(screen.queryByText("iog_ab-the-whole-key")).toBeNull();
    expect(screen.getByRole("button", { name: "Make a key" }), "not any more").toHaveClass("line");
  });

  it("makes one for builds, with the most that it may spend in a day", async () => {
    render(<Builds />);
    fireEvent.change(await screen.findByLabelText("What is the new key for?"), { target: { value: "shop" } });
    fireEvent.click(screen.getByRole("radio", { name: /^The AI of ioGrid/ }));
    expect(screen.queryByLabelText("The most GRID in 24 hours")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /^Order builds/ }));
    const most = screen.getByLabelText("The most GRID in 24 hours");
    expect(most).toHaveAccessibleDescription(/^For what this key orders: each key has its own\./);
    for (const wrong of ["a lot", "0", "-3"]) {
      fireEvent.change(most, { target: { value: wrong } });
      await press("Make a key");
      expect(screen.getByText("Write an amount like 30, or nothing.")).toBeVisible();
    }
    expect(sent("POST /api-keys")).toHaveLength(0);
    fireEvent.change(most, { target: { value: "30.5" } });
    await press("Make a key");
    expect(sent("POST /api-keys")[0]!.body).toEqual({ workspace_id: WORKSPACE, label: "shop", scope: "builds", daily_limit: "30500000000" });
    const once = await screen.findByRole("group", { name: "The key “shop”" });
    expect(within(once).getAllByRole("link").map((a) => a.textContent)).toEqual(GUIDES);
    expect(await screen.findByRole("list", { name: "Keys" })).toHaveTextContent("For builds, at most 30.5 GRID in 24 hours. iog_…-key");
    fireEvent.change(screen.getByLabelText("What is the new key for?"), { target: { value: "without a limit" } });
    await press("Make a key");
    expect(sent("POST /api-keys")[1]!.body).toEqual({ workspace_id: WORKSPACE, label: "without a limit", scope: "builds" });
    await press("End it shop");
    expect(screen.getByRole("dialog", { name: "End the key “shop”?" })).toHaveTextContent("What it has already begun is built to the end, and costs. What still waits is not built, and costs nothing.");
  });

  it("ends one only after a question, and a double press is no answer", async () => {
    keys = [key("my computer")];
    render(<Builds />);
    fireEvent.click(await screen.findByRole("button", { name: "End it my computer" }));
    const sheet = screen.getByRole("dialog", { name: "End the key “my computer”?" });
    fireEvent.click(button("End the key", sheet));
    expect(sent(`DELETE /api-keys/${KEY}`)).toHaveLength(0);
    await press("Keep it", sheet);
    expect(sent(`DELETE /api-keys/${KEY}`)).toHaveLength(0);
    fireEvent.click(screen.getByRole("button", { name: "End it my computer" }));
    keys = [];
    await press("End the key", sheet);
    expect(sent(`DELETE /api-keys/${KEY}`)).toHaveLength(1);
    expect(await screen.findByText("The key “my computer” is ended.")).toBeVisible();
    expect(await screen.findByText("No key yet")).toBeVisible();
  });

  it("that have the same name say what each is for, and what goes on without the key", async () => {
    keys = [
      { ...key("Agenity"), scope: "ai" },
      { ...key("Agenity"), id: `${KEY.slice(0, -1)}3`, scope: "programs" },
      { ...key("Agenity"), id: `${KEY.slice(0, -1)}4` },
    ];
    render(<Builds />);
    const [ai, programs, byHand] = within(await screen.findByRole("list", { name: "Keys" })).getAllByRole("listitem");
    expect(ai).toHaveTextContent("For the AI of ioGrid. iog_…-key");
    expect(programs).toHaveTextContent("For programs on computers. iog_…-key");
    expect(byHand).not.toHaveTextContent("For ");
    const goesOn = /What it has started goes on, and costs/;
    fireEvent.click(button("End it Agenity", ai));
    expect(screen.getByRole("dialog", { name: "End the key “Agenity”?" })).not.toHaveTextContent(goesOn);
    await press("Keep it");
    fireEvent.click(button("End it Agenity", programs));
    expect(screen.getByRole("dialog", { name: "End the key “Agenity”?" })).toHaveTextContent(goesOn);
  });
});
