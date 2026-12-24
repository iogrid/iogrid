import { readFileSync } from "node:fs";
import type { Options } from "postgres";

// The `ssl` option of postgres.js for an sslmode of PostgreSQL. `ca` gives the
// certificate that the verify modes trust; without one they trust what Node
// trusts. web/ and admin/ have the same copy.
export function tls(
  sslmode: string,
  ca: () => string | undefined,
): Options<never>["ssl"] {
  switch (sslmode) {
    case "disable":
      return false;
    case "allow":
    case "prefer":
      return "prefer";
    case "require":
      return "require";
    case "verify-ca":
      return { ca: ca(), checkServerIdentity: () => undefined };
    case "verify-full":
      return { ca: ca() };
    default:
      throw new Error(
        "sslmode must be disable, allow, prefer, require, verify-ca or verify-full",
      );
  }
}

// Splits the two settings that postgres.js does not follow, sslmode and
// sslrootcert, from an address. As in every other client of PostgreSQL, the
// address wins over PGSSLMODE and PGSSLROOTCERT.
export function splitAddress(address: string) {
  const at = address.indexOf("?");
  const query = new URLSearchParams(at < 0 ? "" : address.slice(at + 1));
  const sslmode = query.get("sslmode") || process.env.PGSSLMODE || "prefer";
  const root = query.get("sslrootcert") || process.env.PGSSLROOTCERT;
  query.delete("sslmode");
  query.delete("sslrootcert");
  return {
    address:
      (at < 0 ? address : address.slice(0, at)) +
      (query.size > 0 ? `?${query}` : ""),
    ssl: tls(sslmode, () =>
      root && root !== "system" ? readFileSync(root, "utf8") : undefined,
    ),
  };
}
