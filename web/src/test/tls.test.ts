// @vitest-environment node
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { splitAddress, tls } from "@/db/tls";

const dir = mkdtempSync(path.join(tmpdir(), "tls-"));
const ca = path.join(dir, "ca.crt");
writeFileSync(ca, "PEM");
afterAll(() => rmSync(dir, { recursive: true }));
// Whoever runs the tests may have these set for psql.
beforeEach(() => {
  vi.stubEnv("PGSSLMODE", "");
  vi.stubEnv("PGSSLROOTCERT", "");
});
afterEach(() => vi.unstubAllEnvs());

describe("tls", () => {
  it("only falls back to an unencrypted connection for allow and prefer", () => {
    expect(tls("disable", () => "PEM")).toBe(false);
    expect(tls("allow", () => "PEM")).toBe("prefer");
    expect(tls("prefer", () => "PEM")).toBe("prefer");
    expect(tls("require", () => "PEM")).toBe("require");
  });

  it("checks the certificate for verify-ca, and the name too for verify-full", () => {
    const some = tls("verify-ca", () => "PEM");
    expect(some).toMatchObject({ ca: "PEM" });
    expect(some).toHaveProperty("checkServerIdentity");
    expect(tls("verify-full", () => "PEM")).toEqual({ ca: "PEM" });
  });

  it("refuses a word that PostgreSQL does not know", () => {
    expect(() => tls("true", () => undefined)).toThrow("sslmode must be");
  });
});

describe("splitAddress", () => {
  const address = "postgres://u:p%40ss@db:5432/web";

  it("takes sslmode out of the address and keeps the rest", () => {
    expect(splitAddress(`${address}?sslmode=require&application_name=web`)).toEqual({
      address: `${address}?application_name=web`,
      ssl: "require",
    });
    expect(splitAddress(`${address}?sslmode=disable`)).toEqual({
      address,
      ssl: false,
    });
  });

  it("is prefer without one, as in libpq", () => {
    expect(splitAddress(address)).toEqual({ address, ssl: "prefer" });
  });

  it("takes PGSSLMODE when the address has none", () => {
    vi.stubEnv("PGSSLMODE", "require");
    expect(splitAddress(address).ssl).toBe("require");
    expect(splitAddress(`${address}?sslmode=disable`).ssl).toBe(false);
  });

  it("reads the certificate that the address or PGSSLROOTCERT names", () => {
    const named = splitAddress(
      `${address}?sslmode=verify-full&sslrootcert=${encodeURIComponent(ca)}`,
    );
    expect(named).toEqual({ address, ssl: { ca: "PEM" } });
    vi.stubEnv("PGSSLROOTCERT", ca);
    expect(splitAddress(`${address}?sslmode=verify-full`).ssl).toEqual({
      ca: "PEM",
    });
    expect(
      splitAddress(`${address}?sslmode=verify-full&sslrootcert=system`).ssl,
    ).toEqual({ ca: undefined });
  });
});
