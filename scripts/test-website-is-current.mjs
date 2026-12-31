#!/usr/bin/env node
// test-website-is-current.mjs — is website-is-current.mjs red when it must be, and only then?
//
// Needs git and no network. A small repository takes the place of ours, and a server in this file that of the website.
//
// Usage: node scripts/test-website-is-current.mjs

import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, beforeEach, test } from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("website-is-current.mjs", import.meta.url));
const HEADER = "x-iogrid-commit";

let live; // what the website says in its header, or nothing
let status;
const website = http.createServer((_, res) => {
  if (live) res.setHeader(HEADER, live);
  res.writeHead(status).end("ok");
});
before(() => new Promise((done) => website.listen(0, "127.0.0.1", done)));
after(() => website.close());

let dir;
const git = (when, ...args) =>
  execFileSync("git", ["-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", ...args], {
    cwd: dir,
    encoding: "utf8",
    env: { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", GIT_AUTHOR_DATE: when, GIT_COMMITTER_DATE: when },
  }).trim();
const ago = (hours) => `${Math.floor(Date.now() / 1000) - hours * 3600} +0000`;

/** A commit from some hours ago that changes one file, and is on main. */
function commit(hours, file, text) {
  mkdirSync(path.join(dir, path.dirname(file)), { recursive: true });
  writeFileSync(path.join(dir, file), text);
  git(ago(hours), "add", file);
  git(ago(hours), "commit", "-qm", `${file}: ${text}`);
  return onMain();
}
function onMain() {
  git("", "update-ref", "refs/remotes/origin/main", "HEAD");
  return git("", "rev-parse", "HEAD");
}

beforeEach((t) => {
  dir = mkdtempSync(path.join(tmpdir(), "website-is-current-"));
  t.after?.(() => rmSync(dir, { recursive: true }));
  status = 200;
  live = undefined;
  git("", "init", "-q", "-b", "main");
  commit(500, "web/page", "before the header");
});

function check(address = `http://127.0.0.1:${website.address().port}/healthz`) {
  return new Promise((done) => {
    execFile(process.execPath, [script, address], { cwd: dir, encoding: "utf8" }, (err, said) => done({ exit: err?.code ?? 0, said }));
  });
}
const short = (commit) => commit.slice(0, 9);

test("the newest one is live, whatever else has changed on main", async () => {
  live = commit(100, "web/page", "one");
  commit(90, "coordinator/main.go", "two");
  commit(80, "infra/k8s/base/web/deployment.yaml", "the image of one");
  const { exit, said } = await check();
  assert.equal(exit, 0, said);
  assert.match(said, new RegExp(`is of ${short(live)} \\(4\\.2 days old\\)`));
  assert.match(said, /every change of the website/);
});

test("a change of today may wait, and one of yesterday may not", async () => {
  live = commit(100, "web/page", "one");
  const next = commit(23, "web/page", "two");
  let { exit, said } = await check();
  assert.equal(exit, 0, said);
  assert.match(said, new RegExp(`lacks 1 change.*${short(next)} \\(23\\.0 hours old\\)`));

  live = commit(100, "web/page", "three");
  const late = commit(25, "web/page", "four");
  commit(1, "web/page", "five");
  ({ exit, said } = await check());
  assert.equal(exit, 1, said);
  assert.match(said, new RegExp(`is of ${short(live)}`));
  assert.match(said, new RegExp(`lacks 2 change.*${short(late)} \\(25\\.0 hours old\\)`));
  assert.match(said, /::error::more than 24 hours/);
});

test("the day begins with the merge, not with the work before it", async () => {
  live = commit(100, "web/page", "one");
  git("", "switch", "-qc", "work");
  commit(90, "web/other", "long ago");
  git("", "switch", "-q", "main");
  git(ago(2), "merge", "-q", "--no-ff", "-m", "merged", "work");
  onMain();
  const { exit, said } = await check();
  assert.equal(exit, 0, said);
  assert.match(said, /lacks 1 change.*\(2\.0 hours old\) merged/);
});

test("a website that says no commit is older than the commit that made it say one", async () => {
  const brought = commit(3, "web/src/app/healthz/route.ts", `set("${HEADER}")`);
  let { exit, said } = await check();
  assert.equal(exit, 0, said);
  assert.match(said, new RegExp(`does not say its commit, so it is from before ${short(brought)}`));
  assert.match(said, new RegExp(`lacks 1 change.*${short(brought)}`));

  git("", "reset", "-q", "--hard", "HEAD~1");
  commit(30, "web/src/app/healthz/route.ts", `set("${HEADER}")`);
  commit(2, "web/page", "two");
  ({ exit, said } = await check());
  assert.equal(exit, 1, said);
  assert.match(said, /lacks 2 change/);
});

test("red when nobody can say how old it is", async () => {
  const is = async (words, address) => {
    const { exit, said } = await check(address);
    assert.equal(exit, 1, said);
    assert.match(said, words);
  };
  await is(/::error::nothing on main brings the header/);
  live = "0123456789abcdef0123456789abcdef01234567";
  await is(/::error::the live website is of 012345678, which is not on main/);
  live = "main";
  await is(/::error::the website says no commit/);
  status = 503;
  await is(/::error::.* does not answer: it says 503/);
  await is(/::error::http:\/\/127\.0\.0\.1:1\/ does not answer: ./, "http://127.0.0.1:1/");
});
