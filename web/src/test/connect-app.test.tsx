/** A program asks for a key, and a person answers. With a made-up service; the real one has its tests in Go. */
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectApp } from "@/app/connect/app/connect-app";

const OWN = "11111111-1111-4111-8111-111111111111";
const TEAM = "22222222-2222-4222-8222-222222222222";
const CODE = "WDJB-MJHT";

let mine: { id: string | null; error: string | null; all: { id: string; name: string; own?: boolean }[] };
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => mine }));

let front: boolean;
let asked: { path: string; body: unknown }[];
let answers: Record<string, () => Response>;

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  mine = { id: OWN, error: null, all: [{ id: OWN, name: "ada", own: true }] };
  asked = [];
  answers = {
    "/api/v1/customer/connect/look": () => Response.json({ name: "Agenity", scope: "ai", code: CODE, until: "2030-01-02T03:04:05Z" }),
    "/api/v1/customer/connect": () => new Response(null, { status: 204 }),
  };
  front = true;
  vi.spyOn(document, "hasFocus").mockImplementation(() => front);
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    asked.push({ path: url, body: JSON.parse(String(init.body)) });
    return answers[url]!();
  });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const no = (status: number, code: string) => () => Response.json({ code, message: "in words for a developer" }, { status });
const button = (name: string) => screen.getByRole("button", { name });
const open = (code = CODE) => render(<ConnectApp code={code} account="ada@example.org" />);
/** He says yes as soon as he can. */
const yes = async () => {
  await waitFor(() => expect(button("Yes, connect it")).toBeEnabled());
  fireEvent.click(button("Yes, connect it"));
};
const heading = (name: string | RegExp) => screen.findByRole("heading", { level: 1, name });
/** The clock goes on only so far. On a busy machine 700 real milliseconds can be more than the second that the page asks for. */
const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

describe("a program that asks for a key", () => {
  it("is shown with its code, what it may do and who pays, and gets a yes", async () => {
    open();
    await heading("Connect “Agenity”?");
    expect(screen.getByTestId("its-code")).toHaveTextContent(CODE);
    expect(screen.getByText("Talk, listen and write with the AI of ioGrid. Nothing else.")).toBeVisible();
    expect(screen.getByText("Your balance, ada@example.org.")).toBeVisible();
    expect(screen.getByText(/Say yes only if you have just started this yourself/)).toBeVisible();
    expect(screen.queryByRole("radio")).toBeNull();
    // Nobody has answered for him.
    expect(asked).toEqual([{ path: "/api/v1/customer/connect/look", body: { code: CODE } }]);

    await yes();
    await heading("Connected.");
    expect(asked[1]).toEqual({ path: "/api/v1/customer/connect", body: { code: CODE, yes: true, workspace_id: OWN } });
    expect(screen.getByText(/Go back to Agenity/)).toBeVisible();
    expect(screen.getByRole("link", { name: "See or end its key" })).toHaveAttribute("href", "/builds");
  });

  it("gets a no, which names no balance", async () => {
    open();
    await heading(/Connect/);
    fireEvent.click(button("No"));
    await heading("Not connected.");
    expect(asked[1]!.body).toEqual({ code: CODE, yes: false });
  });

  it("is paid by the balance that is chosen", async () => {
    mine.all.push({ id: TEAM, name: "the team" });
    open();
    await heading(/Connect/);
    expect(screen.getByRole("radio", { name: "My own" })).toBeChecked();
    fireEvent.click(screen.getByRole("radio", { name: "the team" }));
    answers["/api/v1/customer/connect"] = no(403, "owner_or_admin_only");
    await yes();
    expect(await screen.findByRole("alert")).toHaveTextContent("Only its owner or an admin can say yes for this balance.");
    expect(asked[1]!.body).toEqual({ code: CODE, yes: true, workspace_id: TEAM });
    // The other one still can.
    answers["/api/v1/customer/connect"] = () => new Response(null, { status: 204 });
    fireEvent.click(screen.getByRole("radio", { name: "My own" }));
    await yes();
    await heading("Connected.");
  });

  it("gets no yes from a click that was meant for a window over the page", async () => {
    front = false;
    open();
    await heading(/Connect/);
    vi.setTimerTickMode("manual");
    const turn = (to: boolean) => {
      front = to;
      fireEvent(window, new Event(to ? "focus" : "blur"));
    };
    await wait(1_100);
    expect(button("Yes, connect it"), "somebody else's window is in front").toBeDisabled();
    expect(button("No")).toBeEnabled();
    turn(true); // it has closed, and the second click comes
    expect(button("Yes, connect it")).toBeDisabled();
    await wait(500);
    turn(false);
    turn(true);
    await wait(700);
    expect(button("Yes, connect it"), "the second begins again each time").toBeDisabled();
    await wait(500);
    expect(button("Yes, connect it")).toBeEnabled();
    turn(false);
    expect(button("Yes, connect it")).toBeDisabled();
    expect(asked).toHaveLength(1);
  });

  it("gets no yes from a mouse that has just come in, nor from quick clicks, and one in a browser that never says it is in front", async () => {
    front = false;
    open();
    await heading(/Connect/);
    vi.setTimerTickMode("manual");
    const press = () => fireEvent.pointerDown(button("Yes, connect it"));
    await wait(1_100);
    expect(button("Yes, connect it")).toBeDisabled();
    for (let i = 0; i < 4; i++) {
      press();
      await wait(400);
    }
    expect(button("Yes, connect it"), "each press begins the second again").toBeDisabled();
    await wait(700);
    expect(button("Yes, connect it"), "he is here: he has pressed").toBeEnabled();
    press();
    expect(button("Yes, connect it"), "and this press counts").toBeEnabled();
    fireEvent(document.documentElement, Object.assign(new Event("pointerenter"), { pointerType: "touch" }));
    expect(button("Yes, connect it"), "a finger comes in with every press").toBeEnabled();
    fireEvent(document.documentElement, Object.assign(new Event("pointerenter"), { pointerType: "mouse" }));
    expect(button("Yes, connect it"), "a window that floated above it has closed").toBeDisabled();
    await wait(1_100);
    vi.setTimerTickMode("interval", 20);
    await yes();
    await heading("Connected.");
  });

  it("gets no yes before it is known who pays, and a no at any time", async () => {
    mine = { id: null, error: "HTTP 503", all: [] };
    open();
    await heading(/Connect/);
    expect(button("Yes, connect it")).toBeDisabled();
    expect(screen.getByRole("alert")).toHaveTextContent("Your balance cannot be reached right now.");
    fireEvent.click(button("No"));
    await heading("Not connected.");
  });
});

describe("the code", () => {
  it("can be typed", async () => {
    open("");
    await heading("Connect a program");
    expect(asked).toEqual([]);
    fireEvent.click(button("Go on"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Type the code first.");
    fireEvent.change(screen.getByLabelText("The code"), { target: { value: "wdjb mjht" } });
    fireEvent.click(button("Go on"));
    await heading("Connect “Agenity”?");
    expect(asked[0]!.body).toEqual({ code: "wdjb mjht" });
  });

  it.each([
    ["code_unknown", 404, "Nobody waits with this code."],
    ["rate_limited", 429, "Wait ten minutes"],
    ["internal", 500, "nothing was given away"],
  ])("that leads nowhere (%s) says so", async (code, status, words) => {
    answers["/api/v1/customer/connect/look"] = no(status, code);
    open();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(words));
    expect(screen.getByLabelText("The code")).toHaveValue(CODE);
    expect(screen.queryByRole("button", { name: "Yes, connect it" })).toBeNull();
  });

  it("whose time is over during the question leads back to the beginning", async () => {
    open();
    await heading("Connect “Agenity”?");
    answers["/api/v1/customer/connect"] = no(404, "code_unknown");
    await yes();
    await heading("Connect a program");
    expect(screen.getByRole("alert")).toHaveTextContent("It is good for ten minutes");
    expect(screen.getByLabelText("The code")).toHaveValue("");
  });

  it("that wants to run programs says that they go on without the key", async () => {
    open();
    await heading("Connect “Agenity”?");
    expect(screen.queryByText("What stays")).toBeNull();
    cleanup();
    answers["/api/v1/customer/connect/look"] = () => Response.json({ name: "Agenity", scope: "programs", code: CODE, until: "2030-01-02T03:04:05Z", grid_a_day: "70" });
    open();
    await heading("Connect “Agenity”?");
    expect(screen.getByText(/wants to run programs on ioGrid, and you pay for it/)).toBeInTheDocument();
    expect(screen.getByText(/goes on and costs until it is stopped, also when the key has ended/)).toBeInTheDocument();
    expect(screen.getByText(/^At most 70 GRID a day/)).toBeInTheDocument();
    // No programs are taken for this balance: no key, and the person can still say no.
    answers["/api/v1/customer/connect"] = no(409, "programs_off");
    await yes();
    expect(await screen.findByRole("alert")).toHaveTextContent("does not take programs for this balance yet");
    expect(button("No")).toBeEnabled();
  });

  it("names no limit that nobody has told it", async () => {
    answers["/api/v1/customer/connect/look"] = () => Response.json({ name: "Agenity", scope: "programs", code: CODE, until: "2030-01-02T03:04:05Z" });
    open();
    await heading("Connect “Agenity”?");
    expect(screen.getByText("Never more than the balance.")).toBeInTheDocument();
  });

  it("of something that this page has no words for gets no yes", async () => {
    answers["/api/v1/customer/connect/look"] = () => Response.json({ name: "Agenity", scope: "everything", code: CODE, until: "2030-01-02T03:04:05Z" });
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("does not know what the program asks for");
    expect(screen.queryByRole("button", { name: "Yes, connect it" })).toBeNull();
  });
});
