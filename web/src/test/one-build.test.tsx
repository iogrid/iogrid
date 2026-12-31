/** The page of one build: its film and pictures, and its way to TestFlight. With a made-up service. */
import { act, cleanup, fireEvent, render as draw, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OneBuild } from "@/components/builds/one-build";
import { Said } from "@/design";
import type { OneOrdered } from "@/lib/builds";
import type { AppleKey, Upload } from "@/lib/testflight";

import { settles } from "./settles";

const WORKSPACE = "18c9fd5d-0000-4000-8000-000000000001";
const ID = "d".repeat(32);
const ISSUER = "57246542-96fe-1a63-e053-0824d011072a";
/** Not a key: only a text that must not stay anywhere. */
const PRIVATE = "-----BEGIN PRIVATE KEY-----\nthe-private-part\n-----END PRIVATE KEY-----\n";

vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => ({ id: WORKSPACE, error: null, all: [] }), useWorkspaceLink: () => (href: string) => href, NOT_YOURS: "" }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn(), replace: vi.fn() }), usePathname: () => `/builds/${ID}` }));

const build = (part: Partial<OneOrdered> = {}): OneOrdered => ({
  id: ID,
  platform: "ios",
  name: "notes",
  git_ref: "main",
  status: "succeeded",
  submitted_at: "2026-12-20T10:00:00Z",
  started_at: "2026-12-20T10:01:00Z",
  finished_at: "2026-12-20T10:12:30Z",
  results: ["Notes.ipa"],
  shown: [],
  ...part,
});
const upload = (part: Partial<Upload> = {}): Upload => ({ file: "Notes.ipa", state: "uploading", message: "Uploading to Apple: 40 %.", bytes: 1000, bytes_sent: 400, ...part });
const team: AppleKey = { key_id: "ABCDE12345", kind: "team", set_at: "2026-12-21T10:00:00Z" };

let one: OneOrdered;
let key: AppleKey | null;
let uploads: Upload[];
let refused: Record<string, [number, object]>;
let asked: { call: string; query: string; body?: unknown }[];

const fetched = vi.fn(async (url: string, init: RequestInit = {}) => {
  const { pathname, search } = new URL(url, "http://localhost");
  const call = `${init.method ?? "GET"} ${pathname.replace("/api/v1/customer", "").replace(ID, "ID")}`;
  const body = init.body ? JSON.parse(String(init.body)) : undefined;
  asked.push({ call, query: search, body });
  const no = refused[call];
  if (no) return Response.json(no[1], { status: no[0] });
  switch (call) {
    case "GET /builds/ID":
      return Response.json(one);
    case "GET /builds/ID/testflight":
      return Response.json({ uploads });
    case "POST /builds/ID/testflight":
      uploads = [upload({ message: "Getting ready to upload to Apple.", bytes_sent: 0 })];
      return Response.json(uploads[0], { status: 202 });
    case "GET /apple-key":
      return Response.json({ key });
    case "PUT /apple-key":
      key = { key_id: body.key_id, kind: body.issuer_id ? "team" : "individual", set_at: "2026-12-22T10:00:00Z" };
      return Response.json({ key });
    case "DELETE /apple-key":
      key = null;
      return new Response(null, { status: 204 });
    default:
      return Response.json({ error: "no such call" }, { status: 500 });
  }
});
const sent = (call: string) => asked.filter((a) => a.call === call);
const show = () => draw(<Said><OneBuild id={ID} /></Said>);
const press = async (name: string | RegExp, inside: HTMLElement = document.body) => {
  const button = within(inside).getByRole("button", { name });
  await settles(button);
  await act(async () => void fireEvent.click(button));
};
const write = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
/** jsdom's files have no text(). */
const choose = (name: string, text = PRIVATE) =>
  fireEvent.change(screen.getByLabelText("The file from Apple"), { target: { files: [Object.assign(new File([text], name), { text: async () => text })] } });

beforeEach(() => {
  one = build();
  key = null;
  uploads = [];
  refused = {};
  asked = [];
  localStorage.clear();
  sessionStorage.clear();
  vi.stubGlobal("fetch", fetched);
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
  vi.unstubAllGlobals();
});

describe("film and pictures", () => {
  it("plays the film of tests that have failed, and shows their pictures", async () => {
    one = build({
      status: "failed",
      failure: "command",
      results: [],
      shown: [
        { name: "tests.mp4", type: "video/mp4", size_bytes: 3 * 1024 * 1024 },
        { name: "2+start.png", type: "image/png", size_bytes: 1000 },
      ],
      shown_until: "2027-01-03T10:00:00Z",
    });
    show();
    expect(await screen.findByRole("heading", { name: "notes for iPhone" })).toBeVisible();
    expect(screen.getByText(/It did not work: its own command ended with a mistake/)).toBeVisible();
    const at = `/api/v1/customer/builds/${ID}/shown`;
    expect(screen.getByLabelText("Film “tests.mp4”")).toHaveAttribute("src", `${at}/tests.mp4?workspace_id=${WORKSPACE}`);
    expect(screen.getByRole("link", { name: "Save it tests.mp4" })).toHaveAttribute("download", "tests.mp4");
    expect(screen.getByText("tests.mp4, 3.0 MB")).toBeVisible();
    expect(screen.getByRole("img", { name: "Picture “2+start”" })).toHaveAttribute("src", `${at}/2%2Bstart.png?workspace_id=${WORKSPACE}`);
    expect(screen.getByText(/^Only members of this account see them, until (January 3|3 January)\.$/)).toBeVisible();
    expect(screen.queryByRole("heading", { name: "TestFlight" })).toBeNull();
  });

  it("says so when the browser cannot play it", async () => {
    one = build({ shown: [{ name: "tests.mp4", type: "video/mp4", size_bytes: 10 }] });
    show();
    fireEvent.error(await screen.findByLabelText("Film “tests.mp4”"));
    expect(screen.getByRole("alert")).toHaveTextContent("Your browser cannot play this film right now.");
  });

  it("says how to get some when there are none, and not before the build is over", async () => {
    one = build({ platform: "android", results: ["Notes.apk"] });
    const { unmount } = show();
    expect(await screen.findByText(/None are here\. When you order a build with/)).toBeVisible();
    expect(screen.queryByRole("heading", { name: "TestFlight" })).toBeNull();
    unmount();
    one = build({ status: "running", results: [] });
    show();
    expect(await screen.findByText(/It is being built/)).toBeVisible();
    expect(screen.queryByText(/None are here/)).toBeNull();
  });

  it("does not say that a build is gone when only the answer did not come", async () => {
    refused["GET /builds/ID"] = [503, { error: "unavailable" }];
    show();
    expect(await screen.findByText(/Perhaps it is not there any more, or ioGrid does not answer right now/)).toBeVisible();
    refused = {};
    await press("Try again");
    expect(await screen.findByRole("heading", { name: "notes for iPhone" })).toBeVisible();
  });
});

describe("to TestFlight", () => {
  it("takes a team key, shows only its ID afterwards, and then sends the app", async () => {
    show();
    expect(await screen.findByText("To send it, give your Apple key first.")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Send it/ })).toBeNull();

    choose("AuthKey_ABCDE12345.p8");
    expect(screen.getByLabelText("Key ID")).toHaveValue("ABCDE12345");
    await press("Give this key");
    expect(screen.getByRole("alert")).toHaveTextContent("A team key needs its issuer ID.");
    expect(sent("PUT /apple-key")).toHaveLength(0);

    write("Issuer ID", ` ${ISSUER} `);
    await press("Give this key");
    await waitFor(() => expect(sent("PUT /apple-key")).toHaveLength(1));
    expect(sent("PUT /apple-key")[0]!.body).toEqual({ workspace_id: WORKSPACE, key_id: "ABCDE12345", issuer_id: ISSUER, private_key: PRIVATE });
    expect(await screen.findByText("Your Apple key ABCDE12345")).toBeVisible();
    expect(screen.queryByRole("form", { name: "Your Apple key" })).toBeNull();
    expect(document.documentElement.innerHTML + JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain("the-private-part");

    await press("Send it to TestFlight Notes.ipa");
    expect(sent("POST /builds/ID/testflight")[0]!.body).toEqual({ workspace_id: WORKSPACE, file: "Notes.ipa" });
    expect(await screen.findByText("Getting ready to upload to Apple.")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Send it/ })).toBeNull();
  });

  it("takes an individual key without an issuer", async () => {
    show();
    fireEvent.click(await screen.findByRole("radio", { name: /^An individual key/ }));
    expect(screen.queryByLabelText("Issuer ID")).toBeNull();
    choose("downloaded.p8");
    write("Key ID", "ABCDE12345");
    await press("Give this key");
    await waitFor(() => expect(sent("PUT /apple-key")[0]?.body).toMatchObject({ issuer_id: "" }));
    expect(await screen.findByText(/^An individual key, given on/)).toBeVisible();
  });

  it("says at the right place what is wrong with a key, and sends no file that cannot be one", async () => {
    show();
    await screen.findByLabelText("The file from Apple");
    write("Issuer ID", ISSUER);
    await press("Give this key");
    expect(screen.getByLabelText("The file from Apple")).toHaveAccessibleDescription(/This is not the file from Apple/);
    choose("film.p8", "x".repeat(20_000));
    await press("Give this key");
    expect(sent("PUT /apple-key")).toHaveLength(0);

    choose("AuthKey_ABCDE12345.p8");
    refused["PUT /apple-key"] = [400, { error: "validation_failed", message: "key_id is ...", field: "key_id" }];
    await press("Give this key");
    expect(screen.getByLabelText("Key ID")).toHaveAccessibleDescription(/This is not a key ID/);
    refused["PUT /apple-key"] = [422, { error: "apple_refuses_key", message: "Apple does not take this key. Apple says: revoked" }];
    await press("Give this key");
    expect(screen.getByRole("alert")).toHaveTextContent("Apple does not take this key. Apple says: revoked");
    refused["PUT /apple-key"] = [403, { error: "owner_or_admin_only", message: "only an owner" }];
    await press("Give this key");
    expect(screen.getByRole("alert")).toHaveTextContent("Only an owner or an admin of the team can do this.");
  });

  it.each<[Partial<Upload>, string | null, string | null]>([
    [{}, null, null],
    [{ state: "checking", message: "Apple is checking it.", bytes_sent: 1000 }, null, "Open App Store Connect"],
    [{ state: "question", message: "Apple asks one question first.", bytes_sent: 1000 }, null, "Open App Store Connect"],
    [{ state: "ready", message: "It is ready in TestFlight.", bytes_sent: 1000 }, null, "Open App Store Connect"],
    [{ state: "failed", message: "Raise the build number. Apple says: used" }, "Send it again Notes.ipa", null],
  ])("shows how it stands: %o", async (part, button, link) => {
    key = team;
    uploads = [upload(part)];
    show();
    const row = (await within(await screen.findByRole("list", { name: "Apps for TestFlight" })).findAllByRole("listitem"))[0]!;
    expect(row).toHaveTextContent(uploads[0]!.message);
    if (uploads[0]!.state === "uploading") expect(within(row).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "40");
    else expect(within(row).queryByRole("progressbar")).toBeNull();
    expect(within(row).queryAllByRole("button").map((b) => b.textContent)).toEqual(button ? [button] : []);
    expect(within(row).queryAllByRole("link").map((a) => a.textContent)).toEqual(link ? [link] : []);
  });

  it("says in the words of the service why an app cannot go", async () => {
    key = team;
    refused["POST /builds/ID/testflight"] = [422, { error: "not_for_testflight", message: "This app is signed for single iPhones." }];
    show();
    await screen.findByText("It is not sent yet.");
    await press("Send it to TestFlight Notes.ipa");
    expect(await screen.findByRole("alert")).toHaveTextContent("This app is signed for single iPhones.");
  });

  it("deletes the key only after a question", async () => {
    key = team;
    show();
    await screen.findByText("Your Apple key ABCDE12345");
    await press("Delete it");
    const sheet = screen.getByRole("dialog", { name: "Delete the Apple key ABCDE12345?" });
    expect(sheet).toHaveTextContent("At Apple the key stays good until you revoke it");
    expect(sent("DELETE /apple-key")).toHaveLength(0);
    await press("Delete the key", sheet);
    await waitFor(() => expect(sent("DELETE /apple-key")).toHaveLength(1));
    expect(sent("DELETE /apple-key")[0]!.query).toBe(`?workspace_id=${WORKSPACE}`);
    expect(await screen.findByLabelText("The file from Apple")).toBeVisible();
  });

  it("offers nothing while it does not know how it stands", async () => {
    refused["GET /builds/ID/testflight"] = [503, { error: "no_testflight" }];
    show();
    expect(await screen.findByText(/We cannot see right now how it stands/)).toBeVisible();
    expect(screen.queryByLabelText("The file from Apple")).toBeNull();
  });
});
