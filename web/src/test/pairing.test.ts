/** #859 — the install command. */
import { describe, expect, it } from "vitest";

import { detectSystem, installCommand, SYSTEMS } from "@/lib/pairing";

const IOGRID = { site: "https://iogrid.org", api: "https://api.iogrid.org" };

describe("installCommand", () => {
  it("is the agreed command per system", () => {
    expect(installCommand("mac", IOGRID, "t0k")).toBe(
      "curl -fsSL https://iogrid.org/install/mac | IOGRID_PAIR_CODE=t0k sh",
    );
    expect(installCommand("linux", IOGRID, "t0k")).toBe(
      "curl -fsSL https://iogrid.org/install/linux | IOGRID_PAIR_CODE=t0k sh",
    );
    expect(installCommand("win", IOGRID, "t0k")).toBe(
      "$env:IOGRID_PAIR_CODE='t0k'; iwr -useb https://iogrid.org/install/win | iex",
    );
  });

  it("keeps the token off every command line, for sudo writes them down", () => {
    for (const { id } of SYSTEMS) {
      expect(installCommand(id, IOGRID, "t0k")).not.toMatch(/sudo|runas/i);
    }
  });

  it("names the server of another installation, which alone knows the token", () => {
    const at = { site: "https://grid.example", api: "https://api.grid.example" };
    expect(installCommand("linux", at, "t0k")).toBe(
      "curl -fsSL https://grid.example/install/linux | IOGRID_COORDINATOR_URL=https://api.grid.example IOGRID_PAIR_CODE=t0k sh",
    );
    expect(installCommand("win", at, "t0k")).toBe(
      "$env:IOGRID_COORDINATOR_URL='https://api.grid.example'; $env:IOGRID_PAIR_CODE='t0k'; iwr -useb https://grid.example/install/win | iex",
    );
    expect(installCommand("mac", at)).toBe(
      "curl -fsSL https://grid.example/install/mac | IOGRID_COORDINATOR_URL=https://api.grid.example sh",
    );
  });

  it("without a token updates only", () => {
    expect(installCommand("mac", IOGRID)).toBe(
      "curl -fsSL https://iogrid.org/install/mac | sh",
    );
    expect(installCommand("linux", IOGRID)).toBe(
      "curl -fsSL https://iogrid.org/install/linux | sh",
    );
    expect(installCommand("win", IOGRID)).toBe(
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
