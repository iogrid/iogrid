/** The public page: for a stranger, while ioGrid is closed and when it is open. Whoever is signed in goes in. */
import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PublicPage from "@/app/page";
import PhonesPage from "@/app/use/phones/page";
import { SERVICES } from "@/content/services";
import { MAX_DAY, ownerDay, phoneDay } from "@/content/products";
import { PriceBox } from "@/outside/price-box";
import { TellMe } from "@/outside/tell-me";

const now = vi.hoisted(() => ({ cookies: [] as { name: string }[], auth: vi.fn() }));
vi.mock("next/headers", () => ({ cookies: async () => ({ getAll: () => now.cookies }) }));
vi.mock("@/lib/auth", () => ({ auth: now.auth }));
vi.mock("next/navigation", async (real) => ({
  ...(await real<object>()),
  redirect: (to: string) => {
    throw new Error(`to ${to}`);
  },
}));

beforeEach(() => {
  now.cookies = [];
  now.auth.mockReset().mockResolvedValue(null);
  vi.stubEnv("IOGRID_PRIVATE_BETA", "true");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

const show = async () => render(await PublicPage());
const side = (name: string) => within(screen.getByRole("region", { name }));

describe("the public page", () => {
  it("says what one can share and what one can use, and how far each of it is", async () => {
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Share your computer.");
    const share = side("Share your computer");
    for (const system of ["Windows", "Linux", "Mac"]) expect(share.getByText(system)).toBeVisible();
    expect(share.getByRole("link", { name: "Share my computer" })).toHaveAttribute("href", "/macs/new");
    const net = side("One network");
    expect(net.getAllByRole("link").map((a) => a.textContent)).toEqual([
      "Computers Your program runs on them Coming",
      "AI models Answers and speech Coming",
      "VPN Hide where you are Coming",
      "Phones A phone in your browser Today",
      "App builds Your code as a finished app Today",
    ]);
    expect(net.getByText("Two run today, by invitation.")).toBeVisible();
    expect(net.getByText(/Three are coming\./)).toBeVisible();
    expect(side("Use what others share").getByRole("link", { name: "See all five" })).toHaveAttribute("href", "/use");
    expect(now.auth, "a stranger costs no question").not.toHaveBeenCalled();
  });

  it("while ioGrid is closed asks for an invitation, and open leads in", async () => {
    await show();
    expect(screen.getByRole("link", { name: "Ask for an invitation" })).toHaveAttribute("href", "/ask");
    for (const link of screen.getAllByRole("link", { name: "Sign in" })) expect(link).toHaveAttribute("href", "/in");
    cleanup();
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    await show();
    expect(screen.queryByRole("link", { name: /invitation/ })).toBeNull();
  });

  it("has a card for each service, and one that is coming has neither a price nor a way to order it", async () => {
    await show();
    for (const s of SERVICES) {
      const card = screen.getByRole("heading", { level: 3, name: s.name }).closest("li")!;
      expect(within(card).getByRole("link")).toHaveAttribute("href", s.page);
      expect(card).toHaveTextContent(s.mark === "today" ? "Today" : "Coming");
      if (s.mark === "coming") expect(card).not.toHaveTextContent(/\d|GRID/);
    }
  });

  it("is not for whoever is signed in; a session that has ended is none", async () => {
    now.cookies = [{ name: "__Secure-authjs.session-token" }];
    now.auth.mockResolvedValue({ user: { email: "ann@example.org" } });
    await expect(show()).rejects.toThrow("to /home");
    now.auth.mockResolvedValue(null);
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toBeVisible();
  });
});

describe("the page of the phones", () => {
  const show = () => render(<PhonesPage />);

  it("while ioGrid is closed asks a stranger for no more than an invitation, and leads nobody to a shut door", () => {
    show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("A phone in your browser.");
    expect(side("A phone in your browser").getByRole("link", { name: "Ask for an invitation" })).toHaveAttribute("href", "/ask?for=phone");
    expect(side("Your Mac earns").getByRole("link", { name: /^Ask for an invitation/ })).toHaveAttribute("href", "/ask?for=mac");
    expect(screen.queryByRole("link", { name: /Open a phone|Share my Mac/ })).toBeNull();
    for (const link of screen.getAllByRole("link", { name: "Sign in" })) expect(link).toHaveAttribute("href", "/in");
  });

  it("open leads to the phones by way of the door, and to the Macs", () => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    show();
    expect(screen.getAllByRole("link", { name: "Open a phone" })[0]).toHaveAttribute("href", "/in?to=%2Fphones");
    expect(screen.getAllByRole("link", { name: "Share my Mac" })[0]).toHaveAttribute("href", "/macs/new");
    expect(screen.queryByRole("link", { name: /invitation/ })).toBeNull();
  });

  it("shows how a phone opens, with the seconds and the steps, and says that it is shown faster", async () => {
    vi.useFakeTimers();
    show();
    fireEvent.click(screen.getByRole("button", { name: "Watch one open" }));
    const said = () => screen.getByText(/Shown ten times faster/);
    expect(said()).toHaveTextContent("An Android opens. Shown ten times faster: it takes about 40 seconds.");
    expect(screen.getByText("40")).toBeInTheDocument();
    const step = () => screen.getAllByRole("listitem", { hidden: true }).find((li) => li.dataset.at === "now")?.textContent;
    expect(step()).toBe("A Mac takes it");
    const passes = async (steps: number) => {
      for (let i = 0; i < steps; i++) await act(async () => vi.advanceTimersByTime(110));
    };
    await passes(15);
    expect(step()).toBe("The phone starts");
    await passes(20);
    expect(step()).toBe("It opens");
    await passes(5);
    await act(async () => vi.advanceTimersByTime(1_500));
    expect(said()).toHaveTextContent("It is open.");
    expect(screen.queryByText("seconds")).toBeNull();
  });
});

it("says what so many hours a day come to", () => {
  render(<PriceBox />);
  const less = screen.getByRole("button", { name: "Less" });
  expect(less).toBeDisabled();
  expect(screen.getByText("312 GRID, 10.4 a day")).toBeVisible();
  expect(screen.getByText("25")).toBeVisible();
  for (let hour = 1; hour < 24; hour++) fireEvent.click(screen.getByRole("button", { name: "More" }));
  expect(screen.getByText("all day")).toBeVisible();
  expect(screen.getByText(`726 GRID, ${MAX_DAY} a day`)).toBeVisible();
  expect(screen.getByRole("button", { name: "More" })).toBeDisabled();
  expect([phoneDay(1), phoneDay(20), phoneDay(60), MAX_DAY, ownerDay(60), ownerDay(24 * 60)]).toEqual([0.5, 10, 10.4, 24.2, 8.84, 20.57]);
});

describe("Tell me when", () => {
  const vpn = { thing: "vpn", title: "The VPN is not open yet.", lead: "Websites see a home." };
  const send = async () => act(async () => fireEvent.click(screen.getByRole("button", { name: "Tell me when" })));

  it("takes an address, and says that it is one mail and nothing else", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const tellMe = vi.fn().mockResolvedValueOnce({ problem: "Try it again in an hour.", at: 1 }).mockResolvedValue({ mail: "eve@example.org", at: 2 });
    render(<TellMe {...vpn} tellMe={tellMe} />);
    fireEvent.change(screen.getByLabelText("Your mail address"), { target: { value: "eve@example.org" } });
    await send();
    expect(screen.getByRole("alert")).toHaveTextContent("Try it again in an hour.");
    expect(screen.getByLabelText("Your mail address")).toHaveValue("eve@example.org");
    await send();
    expect(Object.fromEntries(tellMe.mock.calls[1]![0])).toEqual({ what: "vpn", mail: "eve@example.org" });
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("We write to you.");
    expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
    expect(screen.getByText("eve@example.org").parentElement).toHaveTextContent("One mail to eve@example.org on the day it opens. Nothing else.");
  });

  it("asks nobody who is signed in for an address", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const tellMe = vi.fn().mockRejectedValue(new Error("no network"));
    render(<TellMe {...vpn} mail="ann@example.org" tellMe={tellMe} />);
    expect(screen.queryByRole("textbox")).toBeNull();
    await send();
    expect(screen.getByRole("alert")).toHaveTextContent("Try it again in a minute.");
  });
});
