#!/usr/bin/env node
// website-is-current.mjs — how old is the website that people see?
//
//   node scripts/website-is-current.mjs [address]
//
// The website says in a header of /healthz which commit it was built from. Each commit on main that changes web/ makes
// an image, and somebody or something has to roll it out. This prints how old the live website is and what it lacks, and
// is red once the oldest change that it lacks has been on main for more than 24 hours: so a merge has a day to go live.
// It is red too when that cannot be said, because the website does not answer or is of a commit that is not on main.
//
// Needs the whole history and a fresh origin/main. Looks only. Tests: test-website-is-current.mjs

import { execFileSync } from "node:child_process";
import { setTimeout as pause } from "node:timers/promises";

const ADDRESS = process.argv[2] ?? "https://iogrid.org/healthz";
const HEADER = "x-iogrid-commit";
const HOURS = 24;
const MAIN = "origin/main";

const git = (...args) => execFileSync("git", args, { encoding: "utf8" }).trim();

/** The changes of the website in a part of main's history, the oldest first. */
const changes = (range, ...options) =>
  git("log", "--first-parent", "--reverse", "--format=%H%x09%ct%x09%s", range, ...options)
    .split("\n")
    .filter(Boolean)
    .map((line) => line.split("\t"))
    .map(([commit, seconds, title]) => ({ commit, at: seconds * 1000, title }));

const age = (at) => {
  const hours = (Date.now() - at) / 3_600_000;
  return hours < 48 ? `${hours.toFixed(1)} hours` : `${(hours / 24).toFixed(1)} days`;
};
const named = ({ commit, at, title }) => `${commit.slice(0, 9)} (${age(at)} old) ${title}`;

async function ask() {
  for (let left = 2; ; left--) {
    try {
      const answer = await fetch(ADDRESS, { redirect: "manual", signal: AbortSignal.timeout(20_000) });
      if (answer.status !== 200) throw new Error(`it says ${answer.status}`);
      return answer.headers.get(HEADER);
    } catch (err) {
      if (left === 0) throw new Error(`${ADDRESS} does not answer: ${err.cause?.message || err.cause?.code || err.message}`);
      await pause(1000);
    }
  }
}

/** What main has and the live website lacks, the oldest first. */
function lacks(live) {
  if (live) {
    if (!/^[0-9a-f]{40}$/.test(live)) throw new Error(`the website says no commit in ${HEADER}`);
    try {
      git("merge-base", "--is-ancestor", live, MAIN);
    } catch {
      throw new Error(`the live website is of ${live.slice(0, 9)}, which is not on main`);
    }
    console.log(`The live website is of ${named(changes(live, "-1")[0])}`);
    return changes(`${live}..${MAIN}`, "--", ":/web");
  }
  // An image from before the header: it lacks at least the commit that brought it.
  const [first] = changes(MAIN, `-S${HEADER}`, "--", ":/web/src/app/healthz/route.ts");
  if (!first) throw new Error(`nothing on main brings the header ${HEADER}`);
  console.log(`The live website does not say its commit, so it is from before ${first.commit.slice(0, 9)}`);
  return [first, ...changes(`${first.commit}..${MAIN}`, "--", ":/web")];
}

try {
  const missing = lacks(await ask());
  if (missing.length === 0) {
    console.log("It has every change of the website that is on main.");
  } else {
    const [oldest] = missing;
    console.log(`It lacks ${missing.length} change(s) of main, the oldest is ${named(oldest)}`);
    if (Date.now() - oldest.at > HOURS * 3_600_000) throw new Error(`more than ${HOURS} hours: roll the website out`);
    console.log(`Not longer than ${HOURS} hours: fine.`);
  }
} catch (err) {
  console.log(`::error::${err.message}`);
  process.exitCode = 1;
}
