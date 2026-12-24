#!/usr/bin/env node
// Tests free-port.mjs: `node scripts/test-free-port.mjs`.

import assert from "node:assert/strict";
import net from "node:net";
import { test } from "node:test";

import { ready, startServer } from "./built-app.mjs";
import { freePort, handedOut, onFreePorts } from "./free-port.mjs";

/** @param {number} port @param {(c: net.Socket) => void} [on] */
const listen = async (port, on = () => {}) => {
  const s = net.createServer(on);
  await new Promise((r, no) => s.once("error", no).listen(port, "127.0.0.1", () => r(undefined)));
  return s;
};
const portOf = (s) => /** @type {net.AddressInfo} */ (s.address()).port;
const inside = (port) => port >= handedOut()[0] && port <= handedOut()[1];

test("no port twice, and none that the system gives to others", async () => {
  const ports = [];
  for (let i = 0; i < 1_000; i++) ports.push(await freePort());
  assert.equal(new Set(ports).size, ports.length, "a port was given out twice");
  assert.deepEqual(ports.filter(inside), []);
  // These are what somebody gets who asks for any: a listener, and a connection.
  const s = await listen(0);
  const c = net.connect(portOf(s), "127.0.0.1");
  await new Promise((r) => c.once("connect", r));
  assert.ok(inside(portOf(s)), `a listener got ${portOf(s)}`);
  assert.ok(inside(c.localPort), `a connection got ${c.localPort}`);
  c.destroy();
  s.close();
});

/**
 * Starts a program as the tests of the built websites do. The first `thefts` times
 * somebody listens on its port after it was chosen and before the program starts:
 * the first one says nothing to who calls, the others hang up.
 * @param {number} thefts
 */
async function serve(thefts) {
  const program = `require("http").createServer((_, r) => r.end()).listen(process.env.PORT, "127.0.0.1")`;
  const thieves = [];
  const tried = [];
  try {
    await onFreePorts(async () => {
      const port = await freePort();
      tried.push(port);
      if (thieves.length < thefts) thieves.push(await listen(port, (c) => thieves.length > 1 && c.destroy()));
      const s = startServer({ site: ".", args: ["-e", program] }, { PORT: String(port) });
      try {
        await ready(s, `http://127.0.0.1:${port}`);
      } finally {
        s.stop();
      }
    });
    return { tried };
  } catch (err) {
    return { err, tried };
  } finally {
    for (const t of thieves) t.close();
  }
}

test("a program whose port was taken starts on another one", async () => {
  const { err, tried } = await serve(2);
  assert.ifError(err);
  assert.equal(new Set(tried).size, 3);
});

test("after three such ports it is an error that says why", async () => {
  const { err, tried } = await serve(3);
  assert.match(String(err), /EADDRINUSE/);
  assert.equal(tried.length, 3);
});

test("any other error is not tried again", async () => {
  let runs = 0;
  await assert.rejects(onFreePorts(async () => { runs++; throw new Error("no database"); }), /no database/);
  assert.equal(runs, 1);
});
