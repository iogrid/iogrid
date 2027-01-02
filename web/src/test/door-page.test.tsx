/** /in and /ask as the server gives them, and the steps that they take. */
import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AskPage from "@/app/ask/page";
import { askForApp, joinList, sendCode } from "@/app/in/actions";
import InPage from "@/app/in/page";
import { after, door, wanted } from "@/lib/door";
import { googleSignInEnabled } from "@/lib/google-oauth";

const now = vi.hoisted(() => ({
  user: undefined as object | undefined,
  keys: {} as { google?: object; apple?: object },
  codes: true,
  organization: undefined as string | undefined,
  asked: undefined as { email: string; at: number; browser: string; listed?: boolean } | undefined,
  askForCode: vi.fn(),
  leaveWish: vi.fn(),
}));
vi.mock("@/lib/auth", () => ({ auth: async () => (now.user ? { user: now.user } : null), signIn: vi.fn() }));
vi.mock("@/lib/identity", () => ({ SignInRefused: class extends Error {} }));
vi.mock("@/lib/sign-in-keys", () => ({ signInKeys: async () => now.keys }));
vi.mock("@/lib/organization", () => ({ organizationButton: () => now.organization }));
vi.mock("@/lib/sign-in-code", () => ({
  signsInByCode: async () => now.codes,
  asked: async () => now.asked,
  askForCode: now.askForCode,
  forgetCode: vi.fn(),
  CodeRefused: class extends Error {},
}));
vi.mock("@/lib/wishes", async (real) => ({ ...(await real<object>()), leaveWish: now.leaveWish }));
vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => [] }) }));
vi.mock("next/navigation", async (real) => ({
  ...(await real<object>()),
  redirect: (to: string) => {
    throw new Error(`to ${to}`);
  },
}));

const open = async (page: typeof InPage, query: object = {}) => render(await page({ searchParams: Promise.resolve(query) }));
const form = (fields: Record<string, string>) => {
  const it = new FormData();
  for (const [name, value] of Object.entries(fields)) it.set(name, value);
  return it;
};

beforeEach(() => {
  vi.stubEnv("AUTH_URL", "https://grid.example");
  vi.stubEnv("IOGRID_PRIVATE_BETA", "true");
  vi.spyOn(console, "error").mockImplementation(() => {}); // the React of the tests knows no action that is a function
  Object.assign(now, { user: undefined, keys: {}, codes: true, organization: undefined, asked: undefined });
  now.askForCode.mockReset().mockResolvedValue(undefined);
  now.leaveWish.mockReset().mockResolvedValue(undefined);
});
afterEach(() => {
  cleanup();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe("googleSignInEnabled", () => {
  it.each([
    [undefined, false],
    ["", false],
    ["   ", false],
    ["phase0-placeholder", false],
    ["  phase0-placeholder  ", false],
    ["PHASE0-PLACEHOLDER", false],
    ["123456789-abcdef.apps.googleusercontent.com", true],
  ])("with the client id %j: %s", (id, on) => expect(googleSignInEnabled(id)).toBe(on));
});

describe("the page that was wanted", () => {
  it.each([
    [undefined, "/home"],
    ["", "/home"],
    ["/", "/home"],
    ["/phones?a=1#b", "/phones?a=1#b"],
    ["https://grid.example/macs/new", "/macs/new"],
    // never another website
    ["https://other.example/x", "/home"],
    ["//other.example/x", "/home"],
    ["/\\other.example/x", "/home"],
    ["/\t/other.example/x", "/home"],
    ["/.//other.example/x", "/home"],
    ["https://grid.example//other.example", "/home"],
    ["javascript:alert(1)", "/home"],
    // never the door again
    ["/in?to=/in", "/home"],
    ["/ask", "/home"],
    ["/account?error=x", "/home"],
    ["/account/sign-in-keys", "/account/sign-in-keys"],
    [["/a", "/b"], "/home"],
  ])("%j leads to %s", (to, page) => expect(wanted(to)).toBe(page));

  it("stands in the address, and one sentence says what comes", () => {
    expect(door("/phones?a=1")).toBe("/in?to=%2Fphones%3Fa%3D1");
    expect(door(undefined, "Verification")).toBe("/in?error=Verification");
    expect(door()).toBe("/in");
    expect(after("/phones")).toBe("Then you are at your phones.");
    expect(after("/macs/new/get?system=mac")).toBe("Then you get ioGrid for your Mac.");
    expect(after("/macs/new/get?system=win")).toBe("Then you get ioGrid for your computer.");
    // Somebody who typed /pc: nobody knows yet which one it is.
    expect(after("/macs/new/get")).toBe("Then you get ioGrid for your computer.");
    expect(after("/connect")).toBe("Then we connect your computer.");
    expect(after("/use/vpn")).toBe("Then your iPhone gets its way through your own home.");
    expect(after("/home")).toBe("");
  });

  it("is where somebody goes who is signed in already, from both pages", async () => {
    now.user = { email: "ann@example.org" };
    await expect(open(InPage, { to: "/phones" })).rejects.toThrow("to /phones");
    await expect(open(InPage, { callbackUrl: "https://grid.example/macs" })).rejects.toThrow("to /macs");
    await expect(open(AskPage)).rejects.toThrow("to /home");
    // What others ask for he has already.
    await expect(open(AskPage, { for: "phone" })).rejects.toThrow("to /phones");
    await expect(open(AskPage, { for: "mac" })).rejects.toThrow("to /macs/new");
  });
});

describe("/in", () => {
  it("says to somebody whose session has ended that nothing is lost", async () => {
    await open(InPage, { to: "/home", error: "SignedOut" });
    expect(screen.getByText("You were signed out. Your GRID are safe.")).toBeInTheDocument();
  });

  it("has Google, Apple and the organization below the address, each only when it works", async () => {
    await open(InPage);
    expect(screen.queryByRole("button", { name: /Google|Apple|Example/ })).toBeNull();
    cleanup();
    Object.assign(now, { keys: { google: {}, apple: {} }, organization: "Sign in with Example" });
    await open(InPage);
    const field = screen.getByLabelText("Your mail address");
    for (const name of ["Continue with Google", "Continue with Apple", "Sign in with Example"]) {
      expect(field.compareDocumentPosition(screen.getByRole("button", { name }))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    }
  });

  it("says why a sign-in did not work, and whoever is not invited hears where he can ask", async () => {
    await open(InPage, { error: "AccessDenied" });
    expect(screen.getByRole("alert")).toHaveTextContent("today ioGrid is open for invited people");
    expect(screen.getByText(/No invitation yet\? Type your address all the same/)).toBeVisible();
    cleanup();
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    await open(InPage, { error: "Verification" });
    expect(screen.getByRole("alert")).toHaveTextContent("This sign-in link was already used or is too old.");
    expect(screen.queryByText(/invit/)).toBeNull();
  });

  it("goes on with the code when this browser has asked for one", async () => {
    now.asked = { email: "ann@example.org", at: Date.now(), browser: "secret-of-the-browser", listed: true };
    const { container } = await open(InPage, { to: "/phones" });
    expect(screen.getByLabelText("Six digits from the mail")).toBeVisible();
    expect(container.innerHTML).not.toContain("secret-of-the-browser");
  });

  it("after somebody has asked for a link promises none", async () => {
    now.codes = false;
    vi.stubEnv("EMAIL_SERVER_HOST", "mail.example.org");
    await open(InPage);
    expect(screen.getByRole("button", { name: "Send me the link" })).toBeVisible();
    cleanup();
    await open(InPage, { type: "email", provider: "nodemailer" });
    expect(screen.getByText("If this address can get a sign-in link now, it is on its way.")).toBeVisible();
    expect(screen.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", "/in");
  });
});

it("/ask is the way in for everybody when ioGrid is not closed", async () => {
  vi.stubEnv("IOGRID_PRIVATE_BETA", "");
  await expect(open(AskPage)).rejects.toThrow("to /in");
  await expect(open(AskPage, { callbackUrl: "/customer" })).rejects.toThrow("to /in?to=%2Fcustomer");
});

describe("somebody who is signed in asks for the app of the iPhone", () => {
  beforeEach(() => {
    now.user = { email: "ann@example.org" };
  });

  it.each(["true", ""])("with one click, and hears that it is written down, while ioGrid is closed: %j", async (closed) => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", closed);
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", "https://releases.example.org/latest/iogrid-vpn.pkg");
    await open(AskPage, { for: "vpn" });
    expect(screen.getByRole("heading", { level: 1, name: "Ask for the iPhone app" })).toBeVisible();
    expect(screen.getByText("ann@example.org")).toBeVisible();
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Ask for the app" }));
    expect(await screen.findByRole("heading", { level: 1, name: "You are on the list." })).toBeVisible();
    expect(now.leaveWish).toHaveBeenCalledExactlyOnceWith({ mail: "ann@example.org", wants: "vpn" });
    expect(screen.getByRole("status")).toHaveTextContent("A person reads it and writes to ann@example.org.");
    // And he need not wait for it.
    expect(screen.getByText(/^A Mac and a computer with Linux can have the VPN at once\./)).toBeVisible();
    expect(screen.getByRole("link", { name: "See how" })).toHaveAttribute("href", "/vpn#devices");
    expect(screen.getByRole("link", { name: "Good" })).toHaveAttribute("href", "/home");
  });

  it("hears of Windows too, once there is a package for it", async () => {
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", "https://releases.example.org/latest/iogrid-vpn-windows-x64.msi");
    await open(AskPage, { for: "vpn" });
    expect(screen.getByText(/^A Windows PC and a computer with Linux can have the VPN at once\./)).toBeVisible();
  });

  it("hears of Android too, once there is an app for it", async () => {
    vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", "https://releases.example.org/latest/iogrid-vpn.apk");
    await open(AskPage, { for: "vpn" });
    expect(screen.getByText(/^An Android phone and a computer with Linux can have the VPN at once\./)).toBeVisible();
  });

  it("hears it when it was not written down, and can try again", async () => {
    now.leaveWish.mockResolvedValue("away");
    await open(AskPage, { for: "vpn" });
    fireEvent.click(screen.getByRole("button", { name: "Ask for the app" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This does not work just now. Try it again in a minute.");
    expect(screen.getByRole("button", { name: "Ask for the app" })).toBeEnabled();
  });

  it("signs in again when his session has ended meanwhile", async () => {
    now.user = undefined;
    expect(await askForApp()).toEqual({ to: "/in?to=%2Fvpn&error=SignedOut", at: expect.any(Number) });
    expect(now.leaveWish).not.toHaveBeenCalled();
  });
});

describe("the address is sent", () => {
  it("while ioGrid is closed asks for a code and for a place on the list, for everybody the same", async () => {
    expect(await sendCode(form({ email: "eve@example.org", wants: "phone" }))).toEqual({ at: expect.any(Number) });
    expect(now.leaveWish).toHaveBeenCalledWith({ mail: "eve@example.org", wants: "phone" });
    expect(now.askForCode).toHaveBeenCalledWith("eve@example.org", true);
  });

  it("asks for the code also when the list is away, and remembers that he is not on it", async () => {
    now.leaveWish.mockResolvedValue("away");
    await sendCode(form({ email: "eve@example.org" }));
    expect(now.askForCode).toHaveBeenCalledWith("eve@example.org", false);
  });

  it("does not put him on the list again with a new code", async () => {
    now.asked = { email: "eve@example.org", at: 1, browser: "x", listed: true };
    await sendCode(form({ email: "eve@example.org" }));
    expect(now.leaveWish).not.toHaveBeenCalled();
    expect(now.askForCode).toHaveBeenCalledWith("eve@example.org", true);
    // another address is another person
    await sendCode(form({ email: "bob@example.org" }));
    expect(now.leaveWish).toHaveBeenCalledOnce();
  });

  it("keeps no list when everybody can come in", async () => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    await sendCode(form({ email: "eve@example.org" }));
    expect(now.leaveWish).not.toHaveBeenCalled();
    expect(now.askForCode).toHaveBeenCalledWith("eve@example.org", false);
  });

  it("says what is wrong with it", async () => {
    now.askForCode.mockResolvedValue("address");
    expect((await sendCode(form({ email: "eve" }))).problem).toBe("This is not one mail address. Look at it once more.");
    now.leaveWish.mockResolvedValue("many");
    expect((await joinList(form({ email: "eve@example.org" }))).problem).toContain("Try it again in an hour.");
    now.leaveWish.mockResolvedValue(undefined);
    expect(await joinList(form({ email: " eve@example.org " }))).toEqual({ listed: "eve@example.org", at: expect.any(Number) });
  });
});
