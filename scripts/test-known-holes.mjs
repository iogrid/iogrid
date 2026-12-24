#!/usr/bin/env node
// test-known-holes.mjs — is known-holes.mjs red when it must be?
//
// Needs no network and no install. A server in this file takes the place of GitHub's
// advisory database: it says what the real one said about a few packages on 24 December
// 2026 (known-holes-answers.json, the fields that are read), or what a broken one might.
//
// Usage: node scripts/test-known-holes.mjs

import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";

const read = (file) => JSON.parse(readFileSync(new URL(file, import.meta.url), "utf8"));
const answers = read("known-holes-answers.json");

// What the database says about the packages in a question, the newest first.
const rightly = (type, asked) =>
  asked
    .flatMap((p) => answers[p] ?? [])
    .filter((a) => a.type === type)
    .sort((a, b) => b.published_at.localeCompare(a.published_at));

// `answer` gets the type, the packages and the number of the page. It gives back a body, or
// { status, body, more }; `more` = there is another page. LOST = the connection breaks,
// SILENT = nothing comes.
const LOST = Symbol("lost");
const SILENT = Symbol("silent");
let answer;
let questions;
const service = http.createServer((req, res) => {
  questions += 1;
  const query = new URL(req.url, "http://localhost").searchParams;
  const page = Number(query.get("page") ?? 1);
  const said = answer(query.get("type"), query.get("affects").split(","), page);
  if (said === SILENT) return;
  if (said === LOST) return void req.socket.destroy();
  const { status = 200, body, more } = said?.body === undefined ? { body: said } : said;
  if (more) {
    query.set("page", page + 1);
    res.setHeader("link", `<https://api.github.com/advisories?${query}>; rel="next"`);
  }
  res.writeHead(status).end(typeof body === "string" ? body : JSON.stringify(body));
});

const dir = mkdtempSync(path.join(tmpdir(), "known-holes-"));
before(async () => {
  writeFileSync(path.join(dir, "pnpm"), '#!/bin/sh\ncat "$LIST"\n', { mode: 0o755 });
  await new Promise((done) => service.listen(0, "127.0.0.1", done));
});
after(() => {
  service.close();
  service.closeAllConnections();
  rmSync(dir, { recursive: true });
});

// The packages web asks for, and others, so that it takes more than one question.
const asked = Object.keys(read("../web/package.json").dependencies);
const whole = [...asked, ...Array.from({ length: 60 }, (_, i) => `other-${i}`)].map((name) => `${name}@0.0.0`);

// Put in front of the check: our server in the place of GitHub, and no time to lose. A pause
// takes no time, and 30 seconds without an answer are 0.3.
const inFront = `
  import { syncBuiltinESMExports } from "node:module";
  import timers from "node:timers/promises";
  const { fetch: ask } = globalThis;
  const { timeout } = AbortSignal;
  globalThis.fetch = (url, o) => ask(url.replace("https://api.github.com", process.env.SERVICE), o);
  AbortSignal.timeout = (ms) => timeout.call(AbortSignal, ms / 100);
  timers.setTimeout = async () => {};
  syncBuiltinESMExports();`;

/** Runs the check as a workflow does; `list` is what pnpm says is installed. */
async function check({ app = "web", event = "pull_request", list = whole, plus = [], says = rightly }) {
  answer = says;
  questions = 0;
  const installed = [...list, ...plus].map((p) => ({ name: p.slice(0, p.lastIndexOf("@")), versions: [p.slice(p.lastIndexOf("@") + 1)] }));
  writeFileSync(path.join(dir, "list.json"), JSON.stringify({ MIT: installed }));
  const run = spawn(
    process.execPath,
    [`--import=data:text/javascript,${encodeURIComponent(inFront)}`, fileURLToPath(new URL("known-holes.mjs", import.meta.url)), app],
    {
      env: {
        PATH: `${dir}${path.delimiter}${process.env.PATH}`,
        LIST: path.join(dir, "list.json"),
        SERVICE: `http://127.0.0.1:${service.address().port}`,
        GITHUB_EVENT_NAME: event,
      },
    },
  );
  let out = "";
  run.stdout.on("data", (d) => (out += d));
  run.stderr.on("data", (d) => (out += d));
  const code = await new Promise((done) => run.on("close", done));
  return { code, out, questions };
}

const wants = (what, input, code, words) =>
  test(what, async () => {
    const run = await check(input);
    assert.equal(run.code, code, run.out);
    if (words) assert.match(run.out, words);
  });

// The answer with each report on a package that is not only there as the known one changed.
const changed = (change) => (type, asked) =>
  rightly(type, asked).map((a) => (/plotly|opsie/.test(a.summary) ? a : { ...a, ...change }));

wants("nothing is known: green", {}, 0, /^web: \d+ packages, 0 malware, 0 critical, 0 high/);

const chalk = { plus: ["chalk@5.6.1"] };
const isRed = /^::error::web: malware chalk@5\.6\.1: .* \(take out chalk = 5\.6\.1\)$/m;
wants("malware: red in a pull request", chalk, 1, isRed);
wants("malware: red in the daily run", { ...chalk, event: "schedule" }, 1, isRed);
wants("malware that is rated low: red in a pull request", { ...chalk, says: changed({ severity: "low" }) }, 1, isRed);
wants("malware that is not rated: red in a pull request", { ...chalk, says: changed({ severity: null }) }, 1, isRed);
const reviewed = { plus: ["flatmap-stream@0.1.1"] };
const isRedToo = /^::error::web: malware flatmap-stream@0\.1\.1: /m;
wants("malware in a reviewed report: red in a pull request", reviewed, 1, isRedToo);
wants("malware that only the title names: red in a pull request", { ...reviewed, says: changed({ cwes: [] }) }, 1, isRedToo);

const ip = { plus: ["ip@2.0.1"] };
wants("a hole without a repaired version: only named in a pull request", ip, 0, /^::warning::web: high ip@2\.0\.1: no repaired version yet /m);
wants("a hole without a repaired version: red in the daily run", { ...ip, event: "schedule" }, 1, /^::error::web: high ip@2\.0\.1: /m);
wants("a hole that is not rated: red", { ...ip, event: "schedule", says: changed({ severity: "unknown" }) }, 1, /^::error::web: unrated ip@2\.0\.1: /m);
wants("a hole with a repaired version: red in a pull request", { plus: ["minimist@0.0.8"] }, 1, /^::error::web: critical minimist@0\.0\.8: .*repaired in 1\.2\.6, 0\.2\.4/m);
wants("a report that was withdrawn: green", { plus: ["minimist@0.0.8"], says: (...q) => rightly(...q).filter((a) => a.withdrawn_at || /plotly|opsie/.test(a.summary)) }, 0);
wants("a hole on the second page: red", { plus: ["minimist@0.0.8"], says: (type, asked, page) => ({ body: rightly(type, asked).slice(page - 1, page), more: page < rightly(type, asked).length }) }, 1);

// The hole that stays in the phone app, whose list comes from its lock file.
const stays = (type, asked) => {
  const it = { ghsa_id: "GHSA-qr28-fpjm-wq7f", type, severity: "high", summary: "what it could do", vulnerabilities: [{ package: { name: "decode-uri-component" } }] };
  return type === "reviewed" && asked.some((p) => p.startsWith("decode-uri-component@")) ? [it, ...rightly(type, asked)] : rightly(type, asked);
};
test("the accepted hole: green, by the name of its package and what it waits for", async () => {
  const { code, out } = await check({ app: "mobile/ios", event: "schedule", says: stays });
  assert.equal(code, 0, out);
  assert.match(out, /^accepted: decode-uri-component@\S+ waits for Expo SDK 58$/m);
  assert.doesNotMatch(out, /what it could do/);
});
wants("an accepted number is malware: red", { app: "mobile/ios", says: (...q) => stays(...q).map((a) => (a.summary === "what it could do" ? { ...a, cwes: [{ cwe_id: "CWE-506" }] } : a)) }, 1);

// "No hole" is only what the database says, not what it leaves out.
const broken = {
  "an empty answer": () => [],
  "an empty answer to one question of several": (type, asked) => (type === "reviewed" && asked.includes("other-59@0.0.0") ? [] : rightly(type, asked)),
  "an empty answer about malware": (type, asked) => (type === "malware" ? [] : rightly(type, asked)),
  "an answer that is cut off": (type, asked) => rightly(type, asked).slice(0, -1),
  "an answer with the wrong type": (type, asked) => rightly("reviewed", asked),
  "reports on other packages": (type, asked) => [...answers["ip@2.0.1"].map((a) => ({ ...a, type })), ...rightly(type, asked)],
  "a report without packages": (type, asked) => rightly(type, asked).map((a) => ({ ...a, vulnerabilities: null })),
  "a list of nothing": () => [null],
  "an object": () => ({ message: "Server Error" }),
  "nothing at all": () => "",
  "a page for people": () => "<!DOCTYPE html>\n<p>Something went wrong</p>\n",
  "half a text": (type, asked) => JSON.stringify(rightly(type, asked)).slice(0, -20),
  "an error three times": () => ({ status: 502, body: [] }),
  "a lost connection three times": () => LOST,
  "no answer three times": () => SILENT,
  "an error on the second page": (type, asked, page) => (page === 1 ? { body: rightly(type, asked), more: true } : { status: 502, body: [] }),
  "a refusal": () => ({ status: 403, body: { message: "API rate limit exceeded" } }),
};
for (const [what, says] of Object.entries(broken)) {
  test(`${what}: red, with one line that says so`, async () => {
    const { code, out } = await check({ ...(what === "an answer that is cut off" ? chalk : {}), says });
    assert.equal(code, 2, out);
    const last = out.replace(/^web: the advisory database: .* Once more in \d+ s\n/gm, "");
    assert.match(last, /^::error::web: not checked: the advisory database could not be asked: [^\n]+\n$/);
  });
}

// A short trouble of the service is no reason to be red, nor to be green.
const twice = (trouble) => {
  let n = 0;
  return (...q) => (n++ < 2 ? trouble : rightly(...q));
};
for (const [what, trouble] of [["502", { status: 502, body: [] }], ["429", { status: 429, body: [] }], ["a lost connection", LOST], ["no answer", SILENT]]) {
  test(`twice ${what}, then the answer: counts`, async () => {
    const good = await check({ says: twice(trouble) });
    assert.equal(good.code, 0, good.out);
    assert.match(good.out, /Once more in 5 s\n.*Once more in 20 s\n/);
    const bad = await check({ ...chalk, says: twice(trouble) });
    assert.equal(bad.code, 1, bad.out);
    assert.match(bad.out, isRed);
  });
}
test("asks three times after an error, once after a refusal", async () => {
  assert.equal((await check({ says: broken["an error three times"] })).questions, 3);
  assert.equal((await check({ says: broken["a refusal"] })).questions, 1);
});

wants("half a list of packages: red", { list: ["next@0.0.0"] }, 2, /^::error::web: not checked: the list of packages lacks /);
wants("no list of packages: red", { list: [] }, 2, /^::error::web: not checked: the list of packages lacks /);
