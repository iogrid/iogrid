// What the tests of the built web and admin share: the server laid out as in its
// image and started, a browser, a stand-in for identity-svc, and a mail server to
// read the sign-in links from. Used by test-web-from-files.mjs, test-request-size.mjs,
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
  if (!existsSync(path.join(to, "server.js"))) throw new Error(`there is no server.js in ${dir}/.next/standalone`);
  if (!existsSync(path.join(to, "node_modules/next"))) throw new Error(`the server in ${dir}/.next/standalone has no packages: run pnpm install in ${dir} and build again`);
  cpSync(path.join(dir, ".next/static"), path.join(to, ".next/static"), { recursive: true });
  if (existsSync(path.join(dir, "public"))) cpSync(path.join(dir, "public"), path.join(to, "public"), { recursive: true });
  const dockerfile = readFileSync(path.join(dir, "Dockerfile"), "utf8");
  for (const [, files] of dockerfile.matchAll(/^COPY --from=build (\S+\.cjs(?: \S+\.cjs)*) \.\/$/gm)) {
    for (const file of files.split(" ")) cpSync(path.join(dir, path.basename(file)), path.join(to, path.basename(file)));
  }
  const cmd = dockerfile.match(/^CMD (\[.*\])$/m);
  if (!cmd) throw new Error(`${dir}/Dockerfile has no CMD`);
  return { site: to, args: /** @type {string[]} */ (JSON.parse(cmd[1]).slice(1)) };
}

/**
 * Starts what `layOut` returned. `out` is what it has written so far, `code` its
 * exit code once it has ended. `end` tells it to end, as a cluster does.
 * @param {{ site: string, args: string[] }} app
 * @param {Record<string, string>} env
 */
export function startServer({ site, args }, env) {
  const p = spawn(process.execPath, args, { cwd: site, env: { NODE_ENV: "production", HOSTNAME: "127.0.0.1", ...env } });
  const s = { out: "", code: /** @type {number | undefined} */ (undefined), stop: () => p.kill("SIGKILL"), end: () => p.kill("SIGTERM") };
  p.stdout.on("data", (d) => (s.out += d));
  p.stderr.on("data", (d) => (s.out += d));
  p.on("close", (code) => (s.code = code ?? -1)); // after its last words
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
 * Waits until the server answers at `url`. Somebody else may listen there, and answer
 * or say nothing at all: then this server has ended, and what it said is the error.
 * @param {ReturnType<typeof startServer>} s
 * @param {string} url
 */
export function ready(s, url) {
  return eventually("the server", async () => {
    const ok = await fetch(url, { signal: AbortSignal.timeout(5_000) }).then((r) => r.ok, () => false);
    if (s.code !== undefined) throw new Error(`the server ended with ${s.code}:\n${s.out}`);
    return ok;
  });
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
 * answers `mayMail` before a sign-in link is made, after `wait`, and `leaves` when
 * it is asked again. It counts no mail of the console before that. `invited` is
 * the list for a website that is closed. It has no sign-in codes.
 */
export async function startIdentity() {
  const state = {
    url: "",
    /** Whom it was asked to sign in. @type {Record<string, any>[]} */
    asked: [],
    /** The mails it was asked about. @type {Record<string, any>[]} */
    mails: [],
    mayMail: 204,
    /** @type {() => unknown} */
    wait: () => {},
    leaves: 204,
    /** @type {string[]} */
    invited: [],
    close: () => server.close(),
  };
  const server = http.createServer(async (req, res) => {
    let body = "";
    for await (const d of req) body += d;
    if (req.url?.startsWith("/internal/v1/sign-in-codes")) {
      res.statusCode = 404;
      res.end();
      return;
    }
    const { authorization, "x-forwarded-for": forwardedFor } = req.headers;
    const question = { path: req.url, authorization, ...JSON.parse(body) };
    const mail = req.url?.match(/^\/internal\/v1\/sign-in-mails(|\/leaves|\/failed)$/);
    if (mail) {
      state.mails.push({ ...question, step: mail[1], forwardedFor });
      const before = question.console && state.mayMail === 204 ? 202 : state.mayMail;
      if (mail[1] === "") await state.wait();
      res.statusCode = mail[1] === "" ? before : mail[1] === "/leaves" ? state.leaves : 204;
      res.end();
      return;
    }
    if (req.url === "/internal/v1/invited") {
      res.statusCode = state.invited.includes(question.email) ? 204 : 403;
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
    /** While true, nobody hears a word. */
    silent: false,
    /** So many milliseconds pass before it takes the text of a mail. */
    slow: 0,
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
    if (state.silent) return;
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
          state.mails.push({ to, text: readable(text.join("\n")) });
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
          setTimeout(() => say("354 go on"), state.slow);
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

/**
 * A mail as a person reads it: its headers, and each part decoded as that part says.
 * A part that names no encoding stays as it is: there, "token=3D" is not a code for
 * "token=" but how a token begins.
 * @param {string} mail
 * @returns {string}
 */
function readable(mail) {
  const empty = `\n${mail}`.indexOf("\n\n"); // the line between the headers and the text
  if (empty < 0) return mail;
  const [head, body] = [mail.slice(0, empty), mail.slice(empty + 1)];
  /** @param {string} name */
  const header = (name) => head.replace(/\n[ \t]+/g, " ").match(new RegExp(`^${name}:(.*)`, "im"))?.[1]?.trim() ?? "";
  const boundary = header("content-type").match(/^multipart\/.*;\s*boundary="?([^";]+)/i)?.[1];
  if (!boundary) return `${head}\n${decoded(body, header("content-transfer-encoding").toLowerCase())}`;
  const parts = `\n${body}`.split(`\n--${boundary}`).slice(1).filter((part) => !part.startsWith("--"));
  return [head, ...parts.map((part) => readable(part.slice(part.indexOf("\n") + 1)))].join("\n");
}

/** @param {string} text @param {string} encoding */
function decoded(text, encoding) {
  if (encoding === "base64") return Buffer.from(text, "base64").toString();
  if (encoding !== "quoted-printable") return text;
  return text
    .replace(/=[ \t]*\n/g, "")
    .replace(/(=[0-9a-f]{2})+/gi, (bytes) => Buffer.from(bytes.replaceAll("=", ""), "hex").toString());
}
