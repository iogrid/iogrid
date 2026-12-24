// What the tests of the built web and admin share: the server laid out as in its
// image and started, a browser, a stand-in for identity-svc, and a mail server to
// read the sign-in links from. Used by test-web-from-files.mjs,
// test-organization-sign-in.mjs and web/tests/journey.

import { spawn } from "node:child_process";
import { cpSync, existsSync, readFileSync } from "node:fs";
import http from "node:http";
import net from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import tls from "node:tls";

/**
 * Copies what `pnpm build` made in `dir` to the new folder `to`, as the
 * Dockerfile does. Returns the folder to start in and the arguments for node.
 * @param {string} dir
 * @param {string} to
 */
export function layOut(dir, to) {
  cpSync(path.join(dir, ".next/standalone"), to, { recursive: true, verbatimSymlinks: true });
  // Built inside the workspace, the app is one folder deeper than in the image.
  const site = [to, path.join(to, path.basename(dir))].find((p) => existsSync(path.join(p, "server.js")));
  if (!site) throw new Error(`there is no server.js in ${dir}/.next/standalone`);
  if (!existsSync(path.join(site, "node_modules/next"))) throw new Error(`the server in ${dir}/.next/standalone has no packages: run pnpm install --ignore-workspace in ${dir} and build again`);
  cpSync(path.join(dir, ".next/static"), path.join(site, ".next/static"), { recursive: true });
  if (existsSync(path.join(dir, "public"))) cpSync(path.join(dir, "public"), path.join(site, "public"), { recursive: true });
  cpSync(path.join(dir, "settings-from-files.cjs"), path.join(site, "settings-from-files.cjs"));
  const cmd = readFileSync(path.join(dir, "Dockerfile"), "utf8").match(/^CMD (\[.*\])$/m);
  if (!cmd) throw new Error(`${dir}/Dockerfile has no CMD`);
  return { site, args: /** @type {string[]} */ (JSON.parse(cmd[1]).slice(1)) };
}

/**
 * Starts what `layOut` returned. `out` is what it has written so far, `code` its
 * exit code once it has ended.
 * @param {{ site: string, args: string[] }} app
 * @param {Record<string, string>} env
 */
export function startServer({ site, args }, env) {
  const p = spawn(process.execPath, args, { cwd: site, env: { NODE_ENV: "production", HOSTNAME: "127.0.0.1", ...env } });
  const s = { out: "", code: /** @type {number | undefined} */ (undefined), stop: () => p.kill("SIGKILL") };
  p.stdout.on("data", (d) => (s.out += d));
  p.stderr.on("data", (d) => (s.out += d));
  p.on("exit", (code) => (s.code = code ?? -1));
  return s;
}

/**
 * Asks `fn` until it returns something, for 60 seconds at most.
 * @template T
 * @param {string} what
 * @param {() => T | Promise<T>} fn
 */
export async function eventually(what, fn, seconds = 60) {
  for (const end = Date.now() + seconds * 1_000; Date.now() < end; await sleep(200)) {
    const v = await fn();
    if (v) return v;
  }
  throw new Error(`waited ${seconds} s for ${what}`);
}

/**
 * A browser with cookies of its own. Every address leads to the server at
 * `base`, and a redirect is returned, not followed.
 * @param {string} base
 */
export function newBrowser(base) {
  const jar = new Map();
  /** @param {string} url @param {RequestInit} [init] */
  return async (url, init = {}) => {
    const r = await fetch(url.replace(/^https?:\/\/[^/]+/, base), {
      redirect: "manual",
      ...init,
      headers: { ...init.headers, cookie: [...jar].map(([k, v]) => `${k}=${v}`).join("; ") },
    });
    for (const c of r.headers.getSetCookie()) {
      const [, k, v] = /** @type {RegExpMatchArray} */ (c.match(/^([^=]+)=([^;]*)/));
      jar.set(k, v);
    }
    return r;
  };
}

/**
 * A stand-in for identity-svc that knows everybody, by the website's id. It
 * answers `mayMail` before a sign-in link is made and `leaves` before its mail
 * leaves.
 */
export async function startIdentity() {
  const state = {
    url: "",
    /** Whom it was asked to sign in. @type {Record<string, any>[]} */
    asked: [],
    /** The mails it was asked about. @type {Record<string, any>[]} */
    mails: [],
    mayMail: 204,
    leaves: 204,
    close: () => server.close(),
  };
  const server = http.createServer(async (req, res) => {
    let body = "";
    for await (const d of req) body += d;
    const { authorization, "x-forwarded-for": forwardedFor } = req.headers;
    const question = { path: req.url, authorization, ...JSON.parse(body) };
    const mail = req.url?.match(/^\/internal\/v1\/sign-in-mails(|\/leaves|\/failed)$/);
    if (mail) {
      state.mails.push({ ...question, step: mail[1], forwardedFor });
      res.statusCode = mail[1] === "" ? state.mayMail : mail[1] === "/leaves" ? state.leaves : 204;
      res.end();
      return;
    }
    state.asked.push(question);
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ id: question.web_id ?? "an-id-of-identity-svc", created: true }));
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", () => r(undefined)));
  state.url = `http://127.0.0.1:${/** @type {net.AddressInfo} */ (server.address()).port}`;
  return state;
}

/** @returns {Promise<number>} a port of 127.0.0.1 that nobody listens on */
export async function freePort() {
  const s = net.createServer();
  await new Promise((r) => s.listen(0, "127.0.0.1", () => r(undefined)));
  const { port } = /** @type {net.AddressInfo} */ (s.address());
  await new Promise((r) => s.close(r));
  return port;
}

/**
 * A mail server. It always offers a login. With `login` it takes mail only
 * after the right one; without, it refuses every login and takes mail from
 * anybody, like a relay inside a cluster. With `cert` it offers STARTTLS.
 * @param {{ login?: { user: string, password: string }, cert?: { key: string, cert: string } }} [options]
 */
export async function startMailServer({ login, cert } = {}) {
  const state = {
    port: 0,
    /** @type {{ to: string, text: string }[]} */
    mails: [],
    /** Every login that arrived, and whether it was encrypted.
     * @type {{ login: string, encrypted: boolean }[]} */
    logins: [],
    /** While true, no mail is taken. */
    full: false,
    close: () => server.close(),
  };

  /** @param {net.Socket} c */
  function talk(c, encrypted = false) {
    let trusted = !login;
    let to = "";
    /** @type {string[] | undefined} */
    let text;
    let buffer = "";
    /** @param {string[]} lines */
    const say = (...lines) => c.write(lines.map((l) => `${l}\r\n`).join(""));
    c.on("error", () => {});
    if (!encrypted) say("220 test");
    /** @param {Buffer} d */
    function hear(d) {
      buffer += d;
      for (let i; (i = buffer.indexOf("\r\n")) >= 0; ) {
        const line = buffer.slice(0, i);
        buffer = buffer.slice(i + 2);
        if (text) {
          if (line !== ".") {
            // The sender doubles a dot at the start of a line.
            text.push(line.replace(/^\./, ""));
            continue;
          }
          // Undoes the quoted-printable encoding of the links.
          state.mails.push({ to, text: text.join("\n").replace(/=\n/g, "").replace(/=3D/g, "=") });
          text = undefined;
          say("250 taken");
        } else if (/^EHLO/i.test(line)) {
          say("250-test", ...(cert && !encrypted ? ["250-STARTTLS"] : []), "250 AUTH PLAIN");
        } else if (/^STARTTLS/i.test(line) && cert && !encrypted) {
          c.off("data", hear);
          say("220 go on");
          talk(new tls.TLSSocket(c, { isServer: true, ...cert }), true);
          return;
        } else if (/^AUTH/i.test(line)) {
          const got = Buffer.from(line.slice(11), "base64").toString();
          state.logins.push({ login: got, encrypted });
          trusted = !!login && got === `\0${login.user}\0${login.password}`;
          say(trusted ? "235 welcome" : "535 wrong login");
        } else if (/^QUIT/i.test(line)) c.end("221 bye\r\n");
        else if (!trusted) say("530 log in first");
        else if (state.full) say("452 no room");
        else if (/^DATA/i.test(line)) {
          text = [];
          say("354 go on");
        } else {
          to = line.match(/^RCPT TO:<([^>]*)>/i)?.[1] ?? to;
          say("250 ok");
        }
      }
    }
    c.on("data", hear);
  }
  const server = net.createServer((c) => talk(c));
  await new Promise((r) => server.listen(0, "127.0.0.1", () => r(undefined)));
  state.port = /** @type {net.AddressInfo} */ (server.address()).port;
  return state;
}
