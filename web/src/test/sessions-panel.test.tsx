/**
 * "Where I am signed in" on /you (#322, #808).
 *
 *   - This browser always stands there, first, and has nothing to press.
 *   - The apps and programs stand below it, the last used one first; one that ran out not at all.
 *   - "Sign it out" asks for DELETE /api/v1/account/sessions/{id} and then for the list again.
 *   - A list that does not answer is said, and is never shown as "nowhere else".
 */
import { afterEach, describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { SignedIn, programOf } from "@/components/you/signed-in";

const apiGet = vi.fn();
const apiDel = vi.fn();
vi.mock("@/lib/api", () => ({
  browserApi: () => ({ get: apiGet, del: apiDel }),
}));

const SID_CURRENT = "11111111-1111-1111-1111-111111111111";
const SID_OTHER1 = "22222222-2222-2222-2222-222222222222";
const SID_OTHER2 = "33333333-3333-3333-3333-333333333333";
const ON_A_MAC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/120.0";
const ON_WINDOWS = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Firefox/121.0";

const NOW = Date.now();
const DAY = 60 * 24;
const ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
const later = (minutes: number) => new Date(NOW + minutes * 60_000).toISOString();

const session = (id: string, user_agent: string, used: number, more = {}) => ({
  id: { value: id },
  user_agent,
  ip_address: "198.51.100.7",
  created_at: ago(used + 60),
  last_used_at: ago(used),
  expires_at: later(7 * DAY),
  is_current: false,
  ...more,
});

/** What the website itself knows about its own browsers. */
let browsers: object[];
const web = vi.fn(async () => ({ ok: true, json: async () => ({ sessions: browsers }) }));

const rows = () => within(screen.getByRole("list", { name: "Where I am signed in" })).getAllByRole("listitem");
const outs = () => screen.queryAllByRole("button", { name: /^Sign it out/ });
/** Until the list of the server is there. */
const there = () => waitFor(() => expect(screen.getByText(/^Other browsers do not stand here/)).toBeInTheDocument());

describe("SignedIn", () => {
  beforeEach(() => {
    apiGet.mockReset();
    apiDel.mockReset();
    web.mockClear();
    browsers = [];
    vi.stubGlobal("fetch", web);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("#808: shows this browser from the website's own list, also when the other list has only one that ran out", async () => {
    browsers = [{ id: "abc1234567890def", is_current: true, user_agent: ON_A_MAC, expires_at: later(7 * DAY), kind: "web" }];
    apiGet.mockResolvedValue({
      sessions: [session(SID_OTHER1, "", 20 * DAY, { expires_at: ago(5 * DAY) })],
    });
    render(<SignedIn />);
    await there();
    await waitFor(() => expect(rows()[0].textContent).toBe("This browserChrome on a MacNow"));
    expect(rows()).toHaveLength(1);
    expect(outs()).toHaveLength(0);
  });

  it("shows this browser with nothing to press when it is signed in nowhere else", async () => {
    apiGet.mockResolvedValue({ sessions: [session(SID_CURRENT, ON_A_MAC, 1, { is_current: true })] });
    render(<SignedIn />);
    await there();
    expect(rows()).toHaveLength(1);
    expect(rows()[0].textContent).toBe("This browserChrome on a MacNow");
    expect(outs()).toHaveLength(0);
  });

  it("puts this browser first and the others by their last use, without their address on the internet", async () => {
    apiGet.mockResolvedValue({
      sessions: [
        session(SID_OTHER1, ON_WINDOWS, 30),
        session(SID_CURRENT, ON_A_MAC, 1, { is_current: true }),
        session(SID_OTHER2, "iogridd/1.0.0", 5),
        session("44444444-4444-4444-4444-444444444444", "Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/120.0", 360),
        session("55555555-5555-5555-5555-555555555555", "curl/8.4.0", 720),
      ],
    });
    render(<SignedIn />);
    await waitFor(() => expect(outs()).toHaveLength(4));
    const said = rows().map((row) => row.textContent ?? "");
    expect(said.map((text) => text.replace(/(Last used|Now).*/, ""))).toEqual([
      "This browserChrome on a Mac",
      "ioGrid on a Mac or PC",
      "Firefox on Windows",
      "Chrome on Android",
      "An app or a program",
    ]);
    expect(said[1]).toMatch(/Last used: .+\d\d:\d\d/);
    expect(said.join()).not.toContain("198.51.100.7");
    // Read aloud, each of the four says which one it ends.
    expect(screen.getByRole("button", { name: "Sign it out there: Firefox on Windows" })).toBeEnabled();
  });

  it("signs one out and asks for the list again", async () => {
    const mine = session(SID_CURRENT, ON_A_MAC, 1, { is_current: true });
    apiGet.mockResolvedValueOnce({ sessions: [mine, session(SID_OTHER1, ON_WINDOWS, 30)] });
    apiGet.mockResolvedValue({ sessions: [mine] });
    apiDel.mockResolvedValueOnce({ ok: true });
    render(<SignedIn />);
    await waitFor(() => expect(outs()).toHaveLength(1));
    fireEvent.click(outs()[0]);
    await waitFor(() => expect(outs()).toHaveLength(0));
    expect(apiDel).toHaveBeenCalledTimes(1);
    expect(apiDel).toHaveBeenCalledWith(`/api/v1/account/sessions/${encodeURIComponent(SID_OTHER1)}`);
    expect(apiGet).toHaveBeenCalledTimes(2);
  });

  it("ends another browser through the website, which alone can", async () => {
    browsers = [{ id: "of the/website", is_current: false, user_agent: ON_WINDOWS, kind: "web" }];
    apiGet.mockResolvedValue({ sessions: [] });
    render(<SignedIn />);
    await waitFor(() => expect(outs()).toHaveLength(1));
    fireEvent.click(outs()[0]);
    await waitFor(() =>
      expect(web).toHaveBeenCalledWith("/account/sessions/web-sessions?id=of%20the%2Fwebsite", { method: "DELETE" }),
    );
    expect(apiDel).not.toHaveBeenCalled();
  });

  it("says when signing out did not work, and leaves the row", async () => {
    apiGet.mockResolvedValue({ sessions: [session(SID_OTHER1, ON_WINDOWS, 30)] });
    apiDel.mockRejectedValueOnce(new Error("boom"));
    render(<SignedIn />);
    await waitFor(() => expect(outs()).toHaveLength(1));
    fireEvent.click(outs()[0]);
    expect(await screen.findByRole("alert")).toHaveTextContent("it may still be signed in");
    expect(outs()).toHaveLength(1);
  });

  it("says when the list does not answer, and still shows this browser", async () => {
    apiGet.mockRejectedValue(new Error("boom"));
    render(<SignedIn />);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("We cannot see right now where else"));
    expect(rows()).toHaveLength(1);
    expect(screen.queryByText(/^Other browsers do not stand here/)).not.toBeInTheDocument();
  });

  it("reads the older spelling of the list as well", async () => {
    apiGet.mockResolvedValue({
      sessions: [
        { id: { value: SID_CURRENT }, userAgent: ON_A_MAC, createdAt: ago(60), lastSeenAt: ago(2), current: true },
        { id: { value: SID_OTHER1 }, userAgent: ON_WINDOWS, createdAt: ago(DAY), lastSeenAt: ago(60), current: false },
      ],
    });
    render(<SignedIn />);
    await waitFor(() => expect(outs()).toHaveLength(1));
    expect(rows()[0].textContent).toContain("Chrome on a Mac");
    expect(rows()[1].textContent).toContain("Firefox on Windows");
  });

  it("does not take an iPhone for a Mac", () => {
    const phone = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1";
    expect(programOf(phone)).toBe("Safari on an iPhone");
    expect(programOf("")).toBe("An app or a program");
  });
});
