#!/usr/bin/env node
// known-holes.mjs — is there a published security hole in what one of the apps is made of?
//
// Asks GitHub's advisory database about every package, in its exact version,
// that the production install of the app contains. Exit code 1:
// - for a release that is itself malware, always;
// - for a critical or a high hole. In a pull request one that has no repaired version
//   yet is only named: the change cannot do anything about it. The daily run is red
//   for it, until it is repaired or stands in ACCEPTED.
// Exit code 2: it could not be found out, which is no "yes".
//
// Usage: GITHUB_TOKEN=... node scripts/known-holes.mjs web|admin|docs-site|mobile/ios
//   needs `pnpm install --prod` (or a full install) in that folder; mobile/ios needs
//   nothing, its package-lock.json says which packages are only for development.
// Test: node scripts/test-known-holes.mjs

import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const APPS = ["web", "admin", "docs-site", "mobile/ios"];

// A hole that stays for now: the app, its GHSA number, and what it waits for.
const ACCEPTED = {
  "mobile/ios": { "GHSA-qr28-fpjm-wq7f": "waits for Expo SDK 58" },
};

// Goes into every question, because its answer is known: the oldest report of its type.
// The newest come first, so an answer without this one is empty or cut off.
const KNOWN = {
  reviewed: { affects: "plotly.js@1.0.0", id: "GHSA-2fqv-h3r5-m4vf" },
  malware: { affects: "opsie@1.0.0", id: "GHSA-5qp4-hqhx-c3q8" },
};

const app = process.argv[2];
if (!APPS.includes(app)) {
  console.error(`usage: known-holes.mjs ${APPS.join("|")}`);
  process.exit(2);
}
const accepted = ACCEPTED[app] ?? {};
const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", app);
const nameOf = (p) => p.slice(0, p.lastIndexOf("@"));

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
const names = new Set(packages.map(nameOf));

// An empty or half list would make every hole disappear. It must have all that package.json
// asks for, but what does not come from the registry by its own name ("file:", "npm:").
const { dependencies } = JSON.parse(readFileSync(path.join(dir, "package.json"), "utf8"));
const missing = Object.keys(dependencies).filter((name) => !dependencies[name].includes(":") && !names.has(name));
if (missing.length) stop(`the list of packages lacks ${missing.join(", ")}`);

const headers = { accept: "application/vnd.github+json" };
if (process.env.GITHUB_TOKEN) headers.authorization = `Bearer ${process.env.GITHUB_TOKEN}`;

/** One answer. After an error of the service or a lost connection it asks again, twice. */
async function get(url) {
  for (const pause of [5, 20, null]) {
    const got = await fetch(url, { headers, signal: AbortSignal.timeout(30_000) })
      .then(async (res) => ({ status: res.status, link: res.headers.get("link") ?? "", text: await res.text() }))
      .catch((e) => ({ lost: e.cause?.message || e.message }));
    if (got.status === 200) return got;
    const why = got.lost ?? `it says ${got.status}`;
    if (pause === null || (!got.lost && got.status !== 429 && got.status < 500)) throw new Error(why);
    console.log(`${app}: the advisory database: ${why}. Once more in ${pause} s`);
    await wait(pause * 1000);
  }
}

function parsed(text) {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

async function ask(type, asked) {
  const about = new Set(asked.map(nameOf));
  const isReport = (a) =>
    typeof a?.ghsa_id === "string" && a.type === type && a.vulnerabilities?.some((v) => about.has(v.package?.name));
  const query = new URLSearchParams({
    ecosystem: "npm",
    type,
    affects: asked.join(","),
    sort: "published",
    direction: "desc",
    per_page: "100",
  });
  const reports = [];
  for (let url = `https://api.github.com/advisories?${query}`; url; ) {
    const { text, link } = await get(url);
    const page = parsed(text);
    if (!Array.isArray(page) || !page.every(isReport)) throw new Error("its answer is no list of reports on these packages");
    reports.push(...page);
    url = /<([^>]+)>; rel="next"/.exec(link)?.[1];
  }
  if (!reports.some((a) => a.ghsa_id === KNOWN[type].id)) throw new Error("its answer is empty or cut off");
  return reports;
}

const ours = (a) => a.vulnerabilities.filter((v) => names.has(v.package?.name));
const found = new Map();
try {
  // Without a type the database leaves malware out.
  for (const type of ["reviewed", "malware"]) {
    for (let i = 0; i < packages.length; i += 50) {
      for (const a of await ask(type, [...packages.slice(i, i + 50), KNOWN[type].affects])) {
        if (!a.withdrawn_at && ours(a).length) found.set(a.ghsa_id, a);
      }
    }
  }
} catch (e) {
  stop(`the advisory database could not be asked: ${e.message}`);
}

// GitHub withdraws the malware report of some releases for a reviewed one that is only
// rated high. That one has CWE-506, embedded malicious code, or says it, as many old ones do.
const isMalware = (a) =>
  a.type === "malware" ||
  a.cwes?.some((c) => c.cwe_id === "CWE-506") ||
  /\bmalware\b|\bmalicious package\b/i.test(a.summary);
const kindOf = (a) => (isMalware(a) ? "malware" : ["critical", "high", "medium", "low"].includes(a.severity) ? a.severity : "unrated");
const of = (kind) => [...found.values()].filter((a) => kindOf(a) === kind);

console.log(
  `${app}: ${packages.length} packages, ` +
    ["malware", "critical", "high", "medium", "low", "unrated"].map((kind) => `${of(kind).length} ${kind}`).join(", "),
);

let red = false;
const grave = ["malware", "critical", "high", "unrated"].flatMap(of);
for (const a of grave) {
  const hit = new Set(ours(a).map((v) => v.package.name));
  const have = packages.filter((p) => hit.has(nameOf(p))).join(", ");
  const repaired = [...new Set(ours(a).map((v) => v.first_patched_version).filter(Boolean))].join(", ");
  if (!isMalware(a) && Object.hasOwn(accepted, a.ghsa_id)) {
    console.log(`accepted: ${have} ${accepted[a.ghsa_id]}`);
  } else if (!isMalware(a) && !repaired && process.env.GITHUB_EVENT_NAME === "pull_request") {
    console.log(`::warning::${app}: ${kindOf(a)} ${have}: no repaired version yet ${a.html_url}`);
  } else {
    red = true;
    const bad = ours(a).map((v) => `${v.package.name} ${v.vulnerable_version_range}`).join(", ");
    const todo = isMalware(a) ? `take out ${bad}` : repaired ? `repaired in ${repaired}` : "no repaired version yet";
    console.log(`::error::${app}: ${kindOf(a)} ${have}: ${a.summary} ${a.html_url} (${todo})`);
  }
}
for (const id of Object.keys(accepted)) {
  if (!grave.some((a) => a.ghsa_id === id)) console.log(`::warning::${app}: ${id} is gone, take it out of ACCEPTED`);
}
process.exit(red ? 1 : 0);
