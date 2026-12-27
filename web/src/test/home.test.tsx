/** The public page: for a stranger, while ioGrid is closed and when it is open. Whoever is signed in goes in. */
import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PublicPage, { metadata } from "@/app/page";
import PhonePage from "@/app/phone/page";
import { MAX_DAY, ownerDay, phoneDay } from "@/content/products";
import { COMING, SERVICES } from "@/lib/services";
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
  it("while ioGrid is closed asks a stranger for no more than an invitation, and leads nobody to a shut door", async () => {
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("One network of people’s own computers.");
    expect(side("Share your computer").getByRole("link", { name: /^Ask for an invitation/ })).toHaveAttribute("href", "/ask?for=mac");
    expect(side("Use what others share").getByRole("link", { name: /^Ask for an invitation/ })).toHaveAttribute("href", "/ask?for=phone");
    expect(screen.queryByRole("link", { name: /Open a phone|Share a computer/ })).toBeNull();
    for (const link of screen.getAllByRole("link", { name: "Sign in" })) expect(link).toHaveAttribute("href", "/in");
    expect(now.auth, "a stranger costs no question").not.toHaveBeenCalled();
  });

  it("shows all computers and the five services first, and says of each whether it runs", async () => {
    await show();
    const text = (e: Element) => e.textContent!.replace(/\s+/g, " ").trim();
    expect(side("Share your computer").getAllByRole("listitem").map(text)).toEqual(["Windows work is coming", "Linux work is coming", "Mac earns today"]);
    const five = within(screen.getByRole("list", { name: "The five services" })).getAllByRole("listitem");
    expect(five.map((li) => text(li.querySelector(".mid")!))).toEqual([
      "Computers Coming A website, a bot, your AI assistant", "AI models Coming Answers, pictures, speech", "VPN Coming Internet through another home",
      "Phones An iPhone or Android in your browser", "App builds Your code becomes a finished app",
    ]);
    expect(side("Use what others share").getAllByRole("listitem").map(text)).toEqual([
      "Computers Coming", "AI models Coming", "VPN Coming", "Phones Today", "App builds Today",
    ]);
    expect(side("Use what others share").getByText("Phones and app builds run today.")).toBeVisible();
    expect(five.map((li) => within(li).getByRole("link").getAttribute("href"))).toEqual(["/soon/box", "/soon/gpu", "/soon/vpn", "/phone#open", "/prices"]);
    for (const li of five.slice(0, 3)) expect(li).not.toHaveTextContent(/GRID|\d|\$/);
  });

  it("shows each of the five in the same shape, with both sides and a picture, and says once whether it runs", async () => {
    const { container } = await show();
    const parts = [...container.querySelectorAll<HTMLElement>(".ser")];
    expect(parts.map((p) => p.querySelector("h2")!.textContent)).toEqual(["Computers", "AI models", "VPN", "Phones", "App builds"]);
    for (const part of parts) {
      const service = SERVICES.find((s) => s.key === part.id)!;
      const inside = within(part);
      expect(inside.getAllByRole("img"), service.name).toHaveLength(1);
      expect(inside.getByText("You share")).toBeVisible();
      expect(inside.getByText("You use")).toBeVisible();
      expect(inside.getByText(service.runs ? "Runs today, by invitation" : COMING)).toBeVisible();
      expect(part.querySelectorAll(".oss > .os"), "Windows, Linux and Mac").toHaveLength(3);
      expect(part.querySelectorAll(".oss > .not")).toHaveLength(3 - service.on.length);
      expect(inside.getAllByRole("link")).toHaveLength(1);
      // What does not run has neither a price nor a number.
      if (!service.runs) expect(part).not.toHaveTextContent(/GRID|\d|\$/);
      else expect(part).toHaveTextContent(/85\s%.*0\.5 GRID, 4 cents/);
    }
  });

  it("changes by itself when a service opens: the price list alone says so", async () => {
    vi.resetModules();
    vi.doMock("@/content/products", async (real) => {
      const all = await real<typeof import("@/content/products")>();
      return { ...all, PRODUCTS: { ...all.PRODUCTS, gpu: { name: "AI models", page: "/models", summary: "It runs.", state: "available", price: "0.2 GRID an answer" } } };
    });
    try {
      const { default: Page, metadata: said } = await import("@/app/page");
      const { container } = render(await Page());
      const part = container.querySelector<HTMLElement>("#models")!;
      expect(part).toHaveClass("runs");
      expect(part).toHaveTextContent(/^AI modelsRuns today.*85\s%.*0\.2 GRID an answer/);
      expect(part).not.toHaveTextContent(COMING);
      expect(within(part).getByRole("link")).toHaveAttribute("href", "/prices");
      const windows = within(screen.getByRole("list", { name: "Computers you can share" })).getAllByRole("listitem")[0];
      expect(windows).toHaveTextContent("earns today");
      expect(said.description).toContain("Coming: Computers, VPN.");
    } finally {
      vi.doUnmock("@/content/products");
      vi.resetModules();
    }
  });

  it("names all five to a search engine too, each with its state", () => {
    expect(metadata.description).toContain("Today, by invitation: Phones, App builds. Coming: Computers, AI models, VPN.");
  });

  it("open leads to the phones by way of the door, and to the Macs", async () => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    await show();
    expect(screen.getAllByRole("link", { name: "Open a phone" })[0]).toHaveAttribute("href", "/in?to=%2Fphones");
    expect(screen.getAllByRole("link", { name: "Share a computer" })[0]).toHaveAttribute("href", "/macs/new");
    expect(screen.queryByRole("link", { name: /invitation/ })).toBeNull();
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
  afterEach(() => window.history.replaceState(null, "", "/"));

  it("while ioGrid is closed asks for an invitation at both sides, and open leads to each", () => {
    render(<PhonePage />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("A phone in your browser.");
    expect(side("A phone in your browser").getByRole("link", { name: "Ask for an invitation" })).toHaveAttribute("href", "/ask?for=phone");
    expect(side("Your Mac earns").getByRole("link", { name: /^Ask for an invitation/ })).toHaveAttribute("href", "/ask?for=mac");
    cleanup();
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    render(<PhonePage />);
    expect(screen.getAllByRole("link", { name: "Open a phone" })[0]).toHaveAttribute("href", "/in?to=%2Fphones");
    expect(screen.getByRole("link", { name: "Share my Mac" })).toHaveAttribute("href", "/macs/new");
  });

  it("lets the phone open for whoever comes from the start page, without a second press", async () => {
    await show();
    const [way] = screen.getAllByRole("link", { name: /^See one open/ });
    const to = way!.getAttribute("href")!;
    cleanup();
    render(<PhonePage />);
    expect(screen.queryByText(/Shown ten times faster/)).toBeNull();
    cleanup();
    window.history.replaceState(null, "", to);
    render(<PhonePage />);
    expect(screen.getByText(/Shown ten times faster/)).toHaveTextContent("An Android opens.");
    expect(screen.getByText("40")).toBeInTheDocument();
  });

  it("shows how a phone opens, with the seconds and the steps, and says that it is shown faster", async () => {
    vi.useFakeTimers();
    render(<PhonePage />);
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
