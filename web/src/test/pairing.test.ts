/** #859 — the install command and how the new machine is recognised. */
import { describe, expect, it } from "vitest";

import {
  baseline,
  detectSystem,
  findMachine,
  installCommand,
} from "@/lib/pairing";
import type { ProviderRef } from "@/lib/types";

describe("installCommand", () => {
  it("is the agreed command per system", () => {
    expect(installCommand("mac", "t0k")).toBe(
      "curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=t0k sh",
    );
    expect(installCommand("linux", "t0k")).toBe(
      "curl -fsSL https://iogrid.org/install/linux | sudo IOGRID_PAIR_CODE=t0k sh",
    );
    expect(installCommand("win", "t0k")).toBe(
      "$env:IOGRID_PAIR_CODE='t0k'; iwr -useb https://iogrid.org/install/win | iex",
    );
  });

  it("without a token updates only", () => {
    expect(installCommand("mac")).toBe(
      "curl -fsSL https://iogrid.org/install/mac | sh",
    );
    expect(installCommand("linux")).toBe(
      "curl -fsSL https://iogrid.org/install/linux | sudo sh",
    );
    expect(installCommand("win")).toBe(
      "iwr -useb https://iogrid.org/install/win | iex",
    );
  });
});

describe("detectSystem", () => {
  it.each([
    ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15", "mac"],
    ["Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0", "win"],
    ["Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Firefox/133.0", "linux"],
    ["Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile", null],
    ["Mozilla/5.0 (Linux; Android 15; Pixel 9) Mobile", null],
    ["Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) Chrome/131.0", null],
    ["", null],
  ])("%s", (ua, want) => {
    expect(detectSystem(ua)).toBe(want);
  });
});

describe("findMachine", () => {
  const T0 = Date.parse("2026-12-23T10:00:00Z");
  const at = (seconds: number) => new Date(T0 + seconds * 1000).toISOString();
  const machine = (
    id: string,
    registered: number,
    seen: number,
  ): ProviderRef => ({
    id: { value: id },
    displayName: `name-${id}`,
    registeredAt: at(registered),
    lastSeenAt: at(seen),
  });
  const token = { token: "t", expires_at: at(1800), expires_in: 1800 };
  const on = machine("on", -9000, -2);
  const off = machine("off", -9000, -600);
  const before = baseline([on, off], token);

  it("finds nothing while the list stays as it was", () => {
    expect(
      findMachine([machine("on", -9000, 30), off], before, null),
    ).toBeNull();
    expect(findMachine([], before, null)).toBeNull();
  });

  it("a new machine is found when it pairs and online when it reports in", () => {
    const paired = findMachine([on, off, machine("new", 60, 60)], before, null);
    expect(paired).toMatchObject({
      id: "new",
      name: "name-new",
      isNew: true,
      online: false,
    });
    const next = findMachine([on, off, machine("new", 60, 65)], before, paired);
    expect(next).toMatchObject({ id: "new", online: true });
  });

  it("a new machine that has reported in already is online at first sight", () => {
    expect(
      findMachine([machine("new", 60, 64)], before, null),
    ).toMatchObject({ isNew: true, online: true });
  });

  it("a machine that was off and is back is found, but is not new", () => {
    const back = findMachine([on, machine("off", -9000, 60)], before, null);
    expect(back).toMatchObject({ id: "off", isNew: false, online: false });
    expect(
      findMachine([on, machine("off", -9000, 66)], before, back),
    ).toMatchObject({ id: "off", online: true });
  });

  it("a new machine wins over one that is back", () => {
    expect(
      findMachine(
        [machine("off", -9000, 60), machine("new", 70, 70)],
        before,
        null,
      ),
    ).toMatchObject({ id: "new" });
  });

  it("uses the server's clock, not the browser's", () => {
    const wrong = baseline([off], {
      token: "t",
      expires_at: at(1800),
      expires_in: 1800,
    });
    expect(wrong.issuedAt).toBe(T0);
  });

  it("names a machine without a name by its id", () => {
    const unnamed = { ...machine("12345678-aaaa", 1, 1), displayName: " " };
    expect(findMachine([unnamed], before, null)?.name).toBe("machine 12345678");
  });
});
