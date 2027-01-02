/** The public page: for a stranger, while ioGrid is closed and when it is open. Whoever is signed in goes in. */
import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PublicPage, { metadata } from "@/app/page";
import PhonePage from "@/app/phone/page";
import { MAX_DAY, ownerDay, phoneDay } from "@/content/products";
import * as api from "@/lib/api";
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
  vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 503 }))); // the places that are there now
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const show = async () => render(await PublicPage());
const side = (name: string) => within(screen.getByRole("region", { name }));

describe("the public page", () => {
  it("while ioGrid is closed asks a stranger for no more than an invitation, and leads nobody to a shut door", async () => {
    await show();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Everyone’s computers, one network.");
    const asks = screen.getAllByRole("link", { name: /^Ask for an invitation/ }).map((a) => a.getAttribute("href"));
    expect(asks[0]).toBe("/ask");
    expect(side("Share your computer").getByRole("link", { name: /^Ask for an invitation/ })).toHaveAttribute("href", "/ask?for=mac");
    expect(screen.queryByRole("link", { name: "Open a phone" })).toBeNull();
    for (const link of screen.getAllByRole("link", { name: "Share a computer" })) expect(link).toHaveAttribute("href", "/providers");
    for (const link of screen.getAllByRole("link", { name: "Sign in" })) expect(link).toHaveAttribute("href", "/in");
    expect(now.auth, "a stranger costs no question").not.toHaveBeenCalled();
  });

  it("shows the five services, what runs first, and says of each whether it runs", async () => {
    const { container } = await show();
    const five = [...within(screen.getByRole("list", { name: "The five services" })).getAllByRole("listitem")].filter((li) => li.classList.contains("one1"));
    expect(five.map((li) => li.id)).toEqual(["vpn", "phones", "builds", "models", "computers"]);
    for (const li of five) {
      const service = SERVICES.find((s) => s.key === li.id)!;
      const inside = within(li);
      expect(li.querySelector(".st"), service.name).toHaveTextContent(`${service.name} ${service.key === "vpn" ? "Runs today" : service.runs ? "Runs today, by invitation" : COMING}`);
      expect(inside.getAllByRole("img"), "one picture, with words for whoever does not see it").toHaveLength(1);
      expect(inside.getAllByRole("link")).toHaveLength(1);
      // What does not run has neither a price nor a number.
      if (!service.runs) expect(li).not.toHaveTextContent(/GRID|\d|\$/);
    }
    expect(five.map((li) => within(li).getByRole("link").getAttribute("href"))).toEqual(["/vpn", "/phone#open", "/prices", "/soon/gpu", "/soon/box"]);
    expect(container.querySelector("#phones")).toHaveTextContent("0.5 GRID, 4 cents");
  });

  // Whoever is invited has Android at once. iPhones are open for a few accounts, and his Home says the same.
  it("promises an iPhone for later, also on the page behind it", async () => {
    const { container } = await show();
    expect(container).toHaveTextContent("Use an Android in your browser, and an iPhone later.");
    expect(screen.getByRole("heading", { level: 3, name: "An Android in your browser, an iPhone later." })).toBeInTheDocument();
    cleanup();
    for (const page of [container, render(<PhonePage />).container]) expect(page).not.toHaveTextContent(/(?:open|app on) an iPhone|iPhone or Android in/i);
  });

  it("says which computers earn today, and what one brings", async () => {
    await show();
    const text = (e: Element) => e.textContent!.replace(/\s+/g, " ").trim();
    const share = side("Share your computer");
    expect(within(share.getByRole("list", { name: "Computers you can share" })).getAllByRole("listitem").map(text)).toEqual(["Windows work is coming", "Linux work is coming", "Mac earns today"]);
    expect(screen.getByRole("region", { name: "Share your computer" })).toHaveTextContent(/85\s% of what they spend.*8\.84GRID a day/);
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
      expect(part).toHaveTextContent(/^AI models Runs today.*0\.2 GRID an answer/);
      expect(part).not.toHaveTextContent(COMING);
      expect(within(part).getByRole("link")).toHaveAttribute("href", "/prices");
      const windows = within(screen.getByRole("list", { name: "Computers you can share" })).getAllByRole("listitem")[0];
      expect(windows).toHaveTextContent("earns today");
      expect(said.description).toContain("Coming: Computers.");
    } finally {
      vi.doUnmock("@/content/products");
      vi.resetModules();
    }
  });

  it("names all five to a search engine too, each with its state", () => {
    expect(metadata.description).toContain("Today, by invitation: VPN, Phones, App builds. Coming: AI models, Computers.");
  });

  it("open leads to the phones by way of the door, and to the Macs", async () => {
    vi.stubEnv("IOGRID_PRIVATE_BETA", "");
    await show();
    expect(screen.getAllByRole("link", { name: "Open a phone" })[0]).toHaveAttribute("href", "/in?to=%2Fphones");
    expect(side("Share your computer").getByRole("link", { name: "Share a computer" })).toHaveAttribute("href", "/macs/new");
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
  const vpn = { thing: "vpn", title: "The VPN is not open yet.", lead: "Websites see a home." } as const;
  const WISHES = "/api/v1/me/wishes";
  const get = vi.fn();
  const del = vi.fn();
  beforeEach(() => {
    get.mockReset().mockResolvedValue({ wishes: [] });
    del.mockReset().mockResolvedValue(undefined);
    vi.spyOn(api, "browserApi").mockReturnValue({ get, del } as unknown as api.ApiClient);
  });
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
    expect(screen.queryByRole("button"), "anybody can type an address: who is a stranger takes nothing back").toBeNull();
    expect(get, "and is told of no list").not.toHaveBeenCalled();
  });

  it("knows on each device what somebody who is signed in asked for, and takes it back", async () => {
    get.mockResolvedValue({ wishes: ["gpu", "vpn"] });
    const tellMe = vi.fn().mockResolvedValue({ mail: "ann@example.org", at: 1 });
    await act(async () => void render(<TellMe {...vpn} mail="ann@example.org" tellMe={tellMe} />));
    const title = screen.getByRole("heading", { level: 1 });
    expect(get).toHaveBeenCalledWith(WISHES);
    expect(title).toHaveTextContent("We write to you.");
    expect(title, "he has done nothing yet").not.toHaveFocus();
    const back = () => act(async () => fireEvent.click(screen.getByRole("button", { name: "Do not write to me" })));
    del.mockRejectedValueOnce(new Error("no network"));
    await back();
    expect(screen.getByRole("alert")).toHaveTextContent("Try it again in a minute.");
    expect(title).toHaveTextContent("We write to you.");
    await back();
    expect(del.mock.calls).toEqual([[`${WISHES}/vpn`], [`${WISHES}/vpn`]]);
    expect(title).toHaveTextContent("The VPN is not open yet.");
    expect(title).toHaveFocus();
    expect(screen.queryByRole("alert")).toBeNull();
    await send();
    expect(title).toHaveTextContent("We write to you.");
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
