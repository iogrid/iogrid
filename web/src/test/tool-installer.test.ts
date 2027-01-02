// @vitest-environment node
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { afterAll, describe, expect, it } from "vitest";

const WEB = path.resolve(__dirname, "../..");
const home = fs.mkdtempSync(path.join(os.tmpdir(), "tool-"));
afterAll(() => fs.rmSync(home, { recursive: true }));

/** Runs iogrid.org/install-cli.sh whole, on a made-up computer, with a tool that only says its version. */
function install(system: "Linux" | "Darwin"): string {
  const at = path.join(home, system);
  fs.mkdirSync(at);
  const program = (name: string, text: string) => fs.writeFileSync(path.join(at, name), `#!/bin/sh\n${text}\n`, { mode: 0o755 });
  program("uname", `case "$1" in -s) echo ${system} ;; *) echo x86_64 ;; esac`);
  program("curl", `while [ "$1" != -o ]; do shift; done; printf '#!/bin/sh\\necho iogrid v0\\n' >"$2"`);
  const r = spawnSync("sh", [path.join(WEB, "public/install-cli.sh")], {
    encoding: "utf8",
    env: { ...process.env, PATH: `${at}:${process.env.PATH}`, HOME: at, IOGRID_PREFIX: at },
  });
  expect(r.status, r.stderr).toBe(0);
  return r.stdout;
}

describe("the installer of the command-line tool", () => {
  it("leads to what a person can have: a key for builds, and the VPN without one", () => {
    const said = install("Linux");
    expect(said).toContain("Installed.");
    expect(said).toContain("Make a key for builds at https://iogrid.org/builds");
    expect(said).toContain("export IOGRID_API_KEY=");
    expect(said).toContain("iogrid build --help");
    expect(said).toMatch(/VPN is another program, and needs no key: https:\/\/iogrid\.org\/vpn\?on=linux\n/);
    // No page shows a customer ID, so nobody could do this step.
    expect(said).not.toMatch(/customer.id|iogrid login/i);
  });

  it("leads a Mac to the page for all devices", () => {
    expect(install("Darwin")).toMatch(/needs no key: https:\/\/iogrid\.org\/vpn\n/);
  });
});
