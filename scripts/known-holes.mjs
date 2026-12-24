#!/usr/bin/env node
// known-holes.mjs — is there a published security hole in what web or admin ships?
//
// Asks GitHub's advisory database about every package, in its exact version,
// that the production install of the app contains. A critical one, or a release
// that is itself malware, ends with exit code 1, a high one is only named. Exit code 2: it could not be found out,
// which is no "yes".
//
// Usage: GITHUB_TOKEN=... node scripts/known-holes.mjs web|admin
//   needs `pnpm install --prod` (or a full install) in that folder.

import { spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";

// A critical hole that cannot be reached in our use: its GHSA number and why.
const ACCEPTED = {};

const app = process.argv[2];
if (app !== "web" && app !== "admin") {
  console.error("usage: known-holes.mjs web|admin");
  process.exit(2);
}
const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", app);

function stop(why) {
  console.error(`::error::${app}: not checked: ${why}`);
  process.exit(2);
}

const list = spawnSync("pnpm", ["licenses", "list", "--prod", "--json", "--ignore-workspace"], {
  cwd: dir,
  encoding: "utf8",
  maxBuffer: 64 * 1024 * 1024,
});
if (list.status !== 0) stop(`pnpm licenses list: ${list.stderr || list.stdout}`);
const packages = Object.values(JSON.parse(list.stdout))
  .flat()
  .flatMap((p) => p.versions.map((v) => `${p.name}@${v}`));
// An empty or half list would make every hole disappear.
if (!packages.some((p) => p.startsWith("next@"))) stop("the list of packages has no next in it");

const headers = { accept: "application/vnd.github+json" };
if (process.env.GITHUB_TOKEN) headers.authorization = `Bearer ${process.env.GITHUB_TOKEN}`;

const found = new Map();
// Without a type the database leaves malware out.
for (const type of ["reviewed", "malware"]) {
  for (let i = 0; i < packages.length; i += 50) {
    const query = new URLSearchParams({ ecosystem: "npm", type, per_page: "100", affects: packages.slice(i, i + 50).join(",") });
    for (let url = `https://api.github.com/advisories?${query}`; url; ) {
      const res = await fetch(url, { headers }).catch((e) => stop(e.message));
      if (!res.ok) stop(`${res.status} from the advisory database`);
      for (const a of await res.json()) {
        // GitHub withdraws the malware entry of some releases for a reviewed one that
        // is only rated high. That one has CWE-506, embedded malicious code, or says it.
        const malware =
          type === "malware" || a.cwes?.some((c) => c.cwe_id === "CWE-506") || /\bmalware\b/i.test(a.summary);
        if (!a.withdrawn_at) found.set(a.ghsa_id, malware ? { ...a, severity: "critical" } : a);
      }
      url = /<([^>]+)>; rel="next"/.exec(res.headers.get("link") ?? "")?.[1];
    }
  }
}

const names = new Set(packages.map((p) => p.slice(0, p.lastIndexOf("@"))));
const line = (a) => {
  const hit = [...new Set(a.vulnerabilities.map((v) => v.package.name).filter((n) => names.has(n)))];
  const have = packages.filter((p) => hit.includes(p.slice(0, p.lastIndexOf("@"))));
  return `${a.severity} ${have.join(", ")}: ${a.summary} ${a.html_url}`;
};
const of = (severity) => [...found.values()].filter((a) => a.severity === severity);
const open = of("critical").filter((a) => !(a.ghsa_id in ACCEPTED));

console.log(
  `${app}: ${packages.length} packages, ${of("critical").length} critical, ${of("high").length} high, ` +
    `${of("medium").length} medium, ${of("low").length} low`,
);
for (const a of of("high")) console.log(`::warning::${app}: ${line(a)}`);
for (const a of of("critical")) {
  if (a.ghsa_id in ACCEPTED) console.log(`accepted: ${line(a)} (${ACCEPTED[a.ghsa_id]})`);
}
for (const a of open) console.log(`::error::${app}: ${line(a)}`);
process.exit(open.length ? 1 : 0);
