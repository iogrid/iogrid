/** The globe and its places: the same as in the iPhone app, and only what our server has said. */
import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";

import VpnPage from "@/app/vpn/page";
import { countryOf, place, placesOf, USUAL } from "@/outside/world/places";
import { landOf, onEarth, Scene } from "@/outside/world/scene";
import { HowMany, LivePlaces, PlaceList, WhoNeedsWhich } from "@/outside/world/world";

vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => [] }) }));

const SWIFT = readFileSync(path.join(process.cwd(), "../mobile/iphone/Shared/Place.swift"), "utf8");
const inTheApp = [...SWIFT.matchAll(/^\s+"([a-z]{2}-[a-z-]+)": \("([^"]+)", "([A-Z]{2})", (-?[\d.]+), (-?[\d.]+)\)/gm)];
const answer = (...ids: string[]) => ({ regions: ids.map((region) => ({ region, healthy_providers: 1, total_providers: 1 })) });

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe("the places", () => {
  it("are those of the iPhone app, each in the same spot", () => {
    expect(inTheApp.length).toBeGreaterThan(30);
    for (const [, id, city, country, latitude, longitude] of inTheApp) {
      expect(place(id!)).toEqual({ id, city, country, at: [Number(latitude), Number(longitude)] });
      expect(countryOf(place(id!)), id).not.toMatch(/^[A-Z]{2}$/);
    }
    for (const p of USUAL) expect(inTheApp.map(([, id]) => id)).toContain(p.id);
  });

  it("a new one has its name from its id, and no light", () => {
    expect(place("pt-porto")).toMatchObject({ id: "pt-porto", city: "Porto", country: "PT" });
    expect(place("pt-porto").at).toBeUndefined();
  });

  it("only one with a computer that answers counts, and nonsense is no answer", () => {
    expect(placesOf({ regions: [{ region: "fr-paris", healthy_providers: 1 }, { region: "gb-london", healthy_providers: 0 }] })?.map((p) => p.id)).toEqual(["fr-paris"]);
    for (const no of [null, "", {}, { regions: 3 }]) expect(placesOf(no) ?? []).toEqual([]);
  });
});

describe("how many there are now", () => {
  const show = () =>
    render(
      <LivePlaces api="https://api.example.org">
        <HowMany />
        <PlaceList />
      </LivePlaces>,
    );

  it("stands there once our server has said it", async () => {
    const asked = vi.fn(async () => Response.json(answer("fr-paris", "us-ohio", "us-oregon")));
    vi.stubGlobal("fetch", asked);
    show();
    expect(screen.getByRole("status")).not.toHaveTextContent(/\d/);
    expect(await screen.findByText("3 places")).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent("3 places in 2 countries are online now");
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual([expect.stringMatching(/France\s*Paris/), expect.stringMatching(/United States\s*Ohio, Oregon/)]);
    expect(asked).toHaveBeenCalledWith("https://api.example.org/v1/vpn/regions", expect.objectContaining({ credentials: "omit" }));
  });

  it("is no number when the server says nothing", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    show();
    await new Promise((soon) => setTimeout(soon, 20));
    expect(screen.getByRole("status")).toHaveTextContent("Every light is a place to go online from");
  });
});

describe("homes and data centers", () => {
  const WHO = "Some websites work only from a home; for the others a data center does as well.";
  const cloud = { kind: "datacenter", address: "fixed", computers: 1 };
  const home = { kind: "home", address: "changing", computers: 1 };
  const unknown = { kind: "unknown", address: "unknown", computers: 1 };
  const show = async (regions: Record<string, object[] | undefined>) => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({ regions: Object.entries(regions).map(([region, kinds]) => ({ region, healthy_providers: kinds?.length ?? 1, kinds })) })));
    render(
      <LivePlaces api="">
        <WhoNeedsWhich>All of them are data centers.</WhoNeedsWhich>
        <HowMany />
        <PlaceList />
      </LivePlaces>,
    );
    await screen.findByText(/^\d+ places$/);
    return screen.getAllByRole("listitem").map((li) => li.textContent);
  };

  it("stand in the list with a word, and with who needs which, when there are both", async () => {
    expect(await show({ "fr-paris": [cloud], "pt-porto": [home], "us-ohio": [cloud, home], "us-oregon": [unknown] })).toEqual([
      expect.stringMatching(/France\s*Paris \(data center\)$/),
      expect.stringMatching(/Porto \(home\)$/),
      expect.stringMatching(/Ohio \(home and data center\), Oregon \(not known\)$/),
    ]);
    expect(screen.getByText(WHO)).toBeVisible();
    expect(screen.queryByText("All of them are data centers.")).toBeNull();
  });

  it.each<[string, Record<string, object[] | undefined>]>([
    ["of one kind", { "fr-paris": [cloud], "us-ohio": [cloud] }],
    ["of one kind, and some that nobody knows", { "fr-paris": [cloud], "us-ohio": [unknown] }],
    ["of a server that does not say it", { "fr-paris": undefined, "us-ohio": undefined }],
    ["with a home that is not on", { "fr-paris": [cloud], "us-ohio": [cloud, { ...home, computers: 0 }] }],
  ])("are not named in a list %s", async (_, regions) => {
    expect(await show(regions)).toEqual([expect.stringMatching(/France\s*Paris$/), expect.stringMatching(/United States\s*Ohio$/)]);
    expect(screen.getByText("All of them are data centers.")).toBeVisible();
    expect(screen.queryByText(WHO)).toBeNull();
  });
});

describe("the page of the VPN", () => {
  it("says for which device it is, what is free, and whose computers they are", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline")));
    vi.stubEnv("IOGRID_PRIVATE_BETA", "true");
    render(await VpnPage({ searchParams: Promise.resolve({}) }));
    const page = screen.getByRole("main");
    expect(page).toHaveTextContent("For Linux, and for the iPhone by invitation.");
    expect(page).toHaveTextContent("2 GB a month are free");
    expect(page).toHaveTextContent("Today they are ioGrid’s own");
    // What is written down stands on the page about privacy; this one promises nothing of it.
    expect(page).not.toHaveTextContent(/no logs|anonymous|nobody can|never stored/i);
  });
});

describe("the globe", () => {
  it("has the land of the app, on a ball", () => {
    const file = readFileSync(path.join(process.cwd(), "public/land.bin"));
    const land = landOf(file.buffer.slice(file.byteOffset, file.byteOffset + file.byteLength) as ArrayBuffer);
    expect(land.length).toBeGreaterThan(2_000);
    for (const v of land.slice(0, 50)) expect(Math.hypot(...(v as unknown as number[]))).toBeCloseTo(1, 1);
    expect(Math.hypot(...(onEarth(51.5, -0.1) as unknown as number[]))).toBeCloseTo(1, 6);
    expect(Scene).toBeTypeOf("function");
  });
});
