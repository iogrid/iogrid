#!/usr/bin/env node
// known-holes.mjs — is there a published security hole in what one of the apps is made of?
//
// Asks GitHub's advisory database about every package, in its exact version,
// that the production install of the app contains. A critical or a high one, or a
// release that is itself malware, ends with exit code 1. In a pull request one that
// has no repaired version yet is only named: the change cannot do anything about it.
// The daily run is red for it, until it is repaired or stands in ACCEPTED.
// Exit code 2: it could not be found out, which is no "yes".
//
// Usage: GITHUB_TOKEN=... node scripts/known-holes.mjs web|admin|docs-site|mobile/ios
//   needs `pnpm install --prod` (or a full install) in that folder; mobile/ios needs
//   nothing, its package-lock.json says which packages are only for development.

import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

// Each app, and a package that its list must contain.
const APPS = { web: "next", admin: "next", "docs-site": "astro", "mobile/ios": "expo" };

// A hole that stays for now: the app, its GHSA number, and why.
const ACCEPTED = {
  "mobile/ios": {
    "GHSA-qr28-fpjm-wq7f":
      "expo-router 56 loads this package with require(), the repaired version can only be imported. Goes with Expo SDK 58, whose router no longer has it",
  },
};

const app = process.argv[2];
if (!Object.hasOwn(APPS, app)) {
  console.error(`usage: known-holes.mjs ${Object.keys(APPS).join("|")}`);
  process.exit(2);
}
const accepted = ACCEPTED[app] ?? {};
const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", app);

function stop(why) {
  console.error(`::error::${app}: not checked: ${why}`);
  process.exit(2);
}

function fromPnpm() {
  const list = spawnSync("pnpm", ["licenses", "list", "--prod", "--json"], {
    cwd: dir,
    encoding: "utf8",
    maxBuffer: 64 * 1024 * 1024,
  });
  if (list.status !== 0) stop(`pnpm licenses list: ${list.stderr || list.stdout}`);
  return Object.values(JSON.parse(list.stdout))
    .flat()
    .flatMap((p) => p.versions.map((v) => `${p.name}@${v}`));
}

function fromNpm() {
  const lock = JSON.parse(readFileSync(path.join(dir, "package-lock.json"), "utf8"));
  return Object.entries(lock.packages)
    .filter(([at, p]) => at.includes("node_modules/") && p.version && !p.dev && !p.link)
    .map(([at, p]) => `${p.name ?? at.slice(at.lastIndexOf("node_modules/") + 13)}@${p.version}`);
}

const packages = [...new Set(app === "mobile/ios" ? fromNpm() : fromPnpm())];
// An empty or half list would make every hole disappear.
if (!packages.some((p) => p.startsWith(`${APPS[app]}@`))) stop(`the list of packages has no ${APPS[app]} in it`);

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

const nameOf = (p) => p.slice(0, p.lastIndexOf("@"));
const names = new Set(packages.map(nameOf));
const ours = (a) => a.vulnerabilities.filter((v) => names.has(v.package.name));
const line = (a) => {
  const hit = new Set(ours(a).map((v) => v.package.name));
  const repaired = [...new Set(ours(a).map((v) => v.first_patched_version).filter(Boolean))];
  const have = packages.filter((p) => hit.has(nameOf(p)));
  return `${a.severity} ${have.join(", ")}: ${a.summary} ${a.html_url} (${repaired.length ? `repaired in ${repaired.join(", ")}` : "no repaired version yet"})`;
};
const of = (severity) => [...found.values()].filter((a) => a.severity === severity);
const grave = [...of("critical"), ...of("high")];
const waits = (a) => process.env.GITHUB_EVENT_NAME === "pull_request" && !ours(a).some((v) => v.first_patched_version);
const open = grave.filter((a) => !Object.hasOwn(accepted, a.ghsa_id));

console.log(
  `${app}: ${packages.length} packages, ${of("critical").length} critical, ${of("high").length} high, ` +
    `${of("medium").length} medium, ${of("low").length} low`,
);
for (const a of grave) {
  if (Object.hasOwn(accepted, a.ghsa_id)) console.log(`accepted: ${line(a)}. ${accepted[a.ghsa_id]}`);
}
for (const id of Object.keys(accepted)) {
  if (!grave.some((a) => a.ghsa_id === id)) console.log(`::warning::${app}: ${id} is gone, take it out of ACCEPTED`);
}
for (const a of open) console.log(`::${waits(a) ? "warning" : "error"}::${app}: ${line(a)}`);
process.exit(open.every(waits) ? 0 : 1);
