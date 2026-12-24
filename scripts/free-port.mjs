// Ports of 127.0.0.1 for the programs that a test starts: for those that cannot listen
// on port 0 and say what they got, because their own address is among their settings,
// or in those of another program. Used by built-app.mjs' users and by
// web/tests/e2e/with-backend.sh; tested by test-free-port.mjs. The Go tests have
// coordinator/shared/freeport.

import { randomInt } from "node:crypto";
import { readFileSync } from "node:fs";
import net from "node:net";

/** What this process gave out, so that two programs that it starts never get the same port. */
const given = new Set();

/**
 * The first and the last port that the system gives to whoever asks for any: to a
 * listener on port 0, and to every outgoing connection.
 */
export function handedOut() {
  try {
    return readFileSync("/proc/sys/net/ipv4/ip_local_port_range", "utf8").trim().split(/\s+/).map(Number);
  } catch {
    return [32768, 65535]; // no Linux; the others begin at 49152
  }
}

/**
 * Whether nobody listens there.
 * @param {number} port
 * @returns {Promise<boolean>}
 */
export function isFree(port) {
  return new Promise((r) => {
    const s = net.createServer();
    s.once("error", () => r(false));
    s.listen(port, "127.0.0.1", () => s.close(() => r(true)));
  });
}

/**
 * A port that nobody listens on, that this process has not given out before, and that
 * nobody gets from the system by chance before the program starts.
 * @returns {Promise<number>}
 */
export async function freePort() {
  const [low, high] = handedOut();
  for (let i = 0; i < 1_000; i++) {
    // From 11000: Chromium refuses to open some ports below, 10080 is the last one.
    const port = randomInt(11_000, 65_536);
    // Where the system hands out all of them, the last tries take one of those.
    if (given.has(port) || (port >= low && port <= high && i < 900)) continue;
    given.add(port);
    if (await isFree(port)) return port;
  }
  throw new Error("there is no free port");
}

/**
 * Runs `start`, which takes its ports from `freePort` and starts programs there.
 * Somebody can still have asked for exactly one of them. When the error says that,
 * `start` has to begin again with other ports, three times in all.
 * @template T
 * @param {() => Promise<T>} start
 * @returns {Promise<T>}
 */
export async function onFreePorts(start) {
  for (let left = 2; ; left--) {
    try {
      return await start();
    } catch (err) {
      if (left === 0 || !/EADDRINUSE|address already in use/.test(String(err))) throw err;
      console.error("somebody has taken a port: once more, with others");
    }
  }
}
