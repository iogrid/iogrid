// What the tests of the built web and admin share: the server laid out as in its
// image, and a mail server to read the sign-in links from. Used by
// test-web-from-files.mjs and web/tests/journey.

import { cpSync, existsSync, readFileSync } from "node:fs";
import net from "node:net";
import path from "node:path";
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
