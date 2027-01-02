// @vitest-environment node
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import http, { type RequestListener } from "node:http";
import { createRequire } from "node:module";
import net, { type AddressInfo } from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { afterEach, describe, expect, it, vi } from "vitest";

// web/ and admin/ have the same copy of this test, too. How the built server keeps
// to the size, with all its routes, is in scripts/test-request-size.mjs.
const app = process.cwd();
const require = createRequire(import.meta.url);
type Options = { routes?: Record<string, number>; within?: number; rest?: number };
const { whole, SIZE, WITHIN, LARGER_AT_ONCE } = require(path.join(app, "request-size.cjs")) as {
  whole: (listener: RequestListener, options?: Options) => RequestListener;
  SIZE: number;
  WITHIN: number;
  LARGER_AT_ONCE: number;
};
const MB = 1 << 20;

const servers: http.Server[] = [];
afterEach(() => {
  for (const s of servers.splice(0)) {
    s.close();
    s.closeAllConnections();
  }
});

/** A server that answers with the length of the body, and what it was asked. */
async function start(options?: Options, listener?: RequestListener) {
  const asked: { url: string; size: number; complete: boolean }[] = [];
  const connections: net.Socket[] = [];
  const server = new http.Server(
    whole(
      listener ??
        (async (req, res) => {
          const one = { url: req.url!, size: 0, complete: req.complete };
          asked.push(one);
          for await (const piece of req) one.size += piece.length;
          res.end(`${one.size}`);
        }),
      options,
    ),
  );
  servers.push(server);
  server.on("connection", (c) => connections.push(c));
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  /** Waits until the server has read all that these callers have written. */
  const heard = (callers: { socket: net.Socket }[]) =>
    vi.waitFor(() => {
      const read = (s: net.Socket) => connections.find((c) => c.remotePort === s.localPort)?.bytesRead;
      expect(callers.map((c) => read(c.socket))).toEqual(callers.map((c) => c.socket.bytesWritten));
    }, 10_000);
  return { port: (server.address() as AddressInfo).port, asked, heard, connections };
}

type Sent = {
  url?: string;
  method?: string;
  headers?: Record<string, string>;
  /** The pieces of the body, and whether it ends. */
  pieces?: (string | Buffer)[];
  stated?: number;
  open?: boolean;
};

/** Sends a request as it is written, and returns what comes until the end. */
function send(port: number, { url = "/", method = "POST", headers = {}, pieces = [], stated, open }: Sent) {
  const socket = net.connect(port, "127.0.0.1");
  let text = "";
  const begin = performance.now();
  const all: Record<string, string> = {
    host: "x",
    connection: "close",
    ...headers,
    ...(stated === undefined ? { "transfer-encoding": "chunked" } : { "content-length": `${stated}` }),
  };
  const lines = Object.entries(all).map(([k, v]) => `${k}: ${v}\r\n`);
  socket.write(`${method} ${url} HTTP/1.1\r\n${lines.join("")}\r\n`);
  for (const piece of pieces) {
    if (stated === undefined) socket.write(`${piece.length.toString(16)}\r\n`);
    socket.write(piece);
    if (stated === undefined) socket.write("\r\n");
  }
  if (stated === undefined && !open) socket.write("0\r\n\r\n");
  const answer = new Promise<{ status: number; headers: string; body: string; ms: number }>((done) => {
    socket.on("data", (d) => (text += d));
    socket.on("error", () => {}); // what came before it counts
    socket.on("close", () => {
      const [head = "", ...rest] = text.split("\r\n\r\n");
      done({
        status: Number(head.split(" ")[1]),
        headers: head.toLowerCase(),
        body: rest.join("\r\n\r\n"),
        ms: performance.now() - begin,
      });
    });
  });
  return { socket, answer, text: () => text };
}

const ask = (port: number, sent: Sent) => send(port, sent).answer;

/** The same body with its length and in chunks. */
const both = (size: number): Sent[] => [
  { stated: size, pieces: [Buffer.alloc(size, "a")] },
  { pieces: [Buffer.alloc(size, "a")] },
];

const words = (kb: number) => `the body of the request is larger than ${kb} KB`;

describe("the size", () => {
  it("is 64 KB, and the whole body is there when the app hears of the request", async () => {
    const { port, asked } = await start();
    for (const size of [1, 5_000, SIZE]) {
      for (const sent of both(size)) {
        expect(await ask(port, sent)).toMatchObject({ status: 200 });
        expect(asked.pop()).toEqual({ url: "/", size, complete: true });
      }
    }
  });

  it("is refused one byte above it, and the app does not hear of it", async () => {
    const { port, asked } = await start();
    for (const method of ["POST", "PUT", "PATCH", "DELETE", "GET", "OPTIONS"]) {
      for (const sent of both(SIZE + 1)) {
        const { status, headers, body } = await ask(port, { ...sent, method });
        expect(status).toBe(413);
        expect(headers).toContain("content-type: application/json");
        expect(headers).toContain("cache-control: no-store");
        expect(JSON.parse(body)).toEqual({ code: "too_large", error: "too_large", message: words(64) });
      }
    }
    expect(asked).toEqual([]);
  });

  it("is refused by the length alone, before a byte of the body", async () => {
    const { port } = await start({ within: 20_000, rest: 100 });
    const { status, ms } = await ask(port, { stated: SIZE + 1 });
    expect(status).toBe(413);
    expect(ms).toBeLessThan(10_000);
  });

  it("counts what arrives, also in small pieces and when it is compressed", async () => {
    const pieces: Buffer[] = [];
    const { port } = await start(undefined, async (req, res) => {
      for await (const piece of req) pieces.push(piece as Buffer);
      res.end();
    });
    const body = Array.from({ length: 20_000 }, (_, i) => Buffer.from(String.fromCharCode(97 + (i % 26))));
    expect((await ask(port, { pieces: body, headers: { "content-encoding": "gzip" } })).status).toBe(200);
    expect(Buffer.concat(pieces).equals(Buffer.concat(body))).toBe(true);
    const more = Array.from({ length: SIZE / 16 + 1 }, () => Buffer.alloc(16, "a"));
    expect((await ask(port, { pieces: more })).status).toBe(413);
  });

  it("does not hold up a request without a body", async () => {
    const { port, asked } = await start();
    expect((await ask(port, { method: "GET", stated: 0 })).status).toBe(200);
    const res = await fetch(`http://127.0.0.1:${port}/page`);
    expect(await res.text()).toBe("0");
    expect(asked.map((a) => a.url)).toEqual(["/", "/page"]);
  });

  it("keeps the connection for the next request, unless one was refused", async () => {
    const { port, asked } = await start();
    const one = (body: string) => `POST /${body.length} HTTP/1.1\r\nhost: x\r\ncontent-length: ${body.length}\r\n\r\n${body}`;
    const last = one("ccc").replace("host: x", "host: x\r\nconnection: close");
    const { socket, answer } = send(port, { url: "/first", stated: 2, pieces: ["xx"], headers: { connection: "keep-alive" } });
    socket.write(one("bbbb") + last); // without waiting for the answers
    const { body } = await answer;
    expect(body.match(/HTTP\/1\.1 200/g)).toHaveLength(2);
    expect(asked.map((a) => [a.url, a.size])).toEqual([["/first", 2], ["/4", 4], ["/3", 3]]);

    const refused = await ask(port, { ...both(SIZE + 1)[0], headers: { connection: "keep-alive" } });
    expect(refused.status).toBe(413);
    expect(refused.headers).toContain("connection: close");
  });
});

describe("the answer to a refused request", () => {
  it("arrives while the caller is still sending, and the rest is dropped", async () => {
    const { port, asked } = await start();
    const { status, body } = await ask(port, { stated: 20 * MB, pieces: [Buffer.alloc(20 * MB)] });
    expect([status, JSON.parse(body).code]).toEqual([413, "too_large"]);
    expect(asked).toEqual([]);
  });

  it("ends a caller who does not stop", async () => {
    const { port } = await start({ rest: 200 });
    const { socket, answer } = send(port, { pieces: [Buffer.alloc(SIZE + 1)], open: true });
    const more = setInterval(() => socket.write("1\r\na\r\n"), 20);
    const { status, ms } = await answer;
    clearInterval(more);
    expect(status).toBe(413);
    expect(ms).toBeGreaterThanOrEqual(190); // he can go on for so long, and reads the answer
    expect(ms).toBeLessThan(10_000);
  });

  it("is plain words for a browser and for a server action", async () => {
    const { port } = await start({ rest: 100 });
    for (const headers of [
      { accept: "text/html,application/xhtml+xml,*/*;q=0.8" },
      { accept: "text/x-component", "next-action": "4".repeat(42) },
    ] as Record<string, string>[]) {
      const answer = await ask(port, { stated: SIZE + 1, headers });
      expect(answer).toMatchObject({ status: 413, body: words(64) });
      expect(answer.headers).toContain("content-type: text/plain");
    }
  });

  it("has no body after a HEAD", async () => {
    const { port } = await start({ rest: 60_000 });
    const { socket, answer, text } = send(port, { method: "HEAD", stated: SIZE + 1 });
    await vi.waitFor(() => expect(text()).toContain("\r\n\r\n"), 4_000); // at once, not when the rest is over
    socket.destroy();
    expect(await answer).toMatchObject({ status: 413, body: "" });
  });
});

describe("the time", () => {
  it("is 20 seconds, as for the services", () => {
    expect(WITHIN).toBe(20_000);
  });

  it("ends a body that has not arrived in it, and the app does not hear of it", async () => {
    const { port, asked } = await start({ within: 300, rest: 100 });
    for (const sent of [
      { stated: 10 },
      { stated: 10, pieces: ["half"] },
      { pieces: ["half"], open: true },
    ]) {
      const { status, body, ms } = await ask(port, sent);
      expect(status).toBe(408);
      expect(JSON.parse(body)).toEqual({
        code: "late_body",
        error: "late_body",
        message: "the body of the request did not arrive in time",
      });
      expect(ms).toBeGreaterThan(290);
    }
    expect(asked).toEqual([]);
  });

  it.each([3, SIZE + 1])("is over with the last byte of %i: the app may take longer for its answer", async (size) => {
    const { port } = await start({ within: 200, routes: { "POST /": MB } }, async (_req, res) => {
      await sleep(500);
      res.end("done");
    });
    for (const sent of both(size)) {
      expect(await ask(port, sent)).toMatchObject({ status: 200, body: "done" });
    }
  });

  it("ends for a caller who leaves, and the app does not hear of him", async () => {
    const { port, asked } = await start({ within: 200 });
    const { socket } = send(port, { stated: 10, pieces: ["half"] });
    await sleep(50);
    socket.destroy();
    await sleep(400);
    expect(asked).toEqual([]);
  });
});

describe("a route that takes more", () => {
  const routes = { "POST /long/list": MB };

  it("takes as much as larger-bodies.cjs says, for its method and path only", async () => {
    const { port, asked } = await start({ routes });
    for (const sent of both(MB)) {
      expect((await ask(port, { ...sent, url: "/long/list?a=/b" })).status).toBe(200);
      expect(asked.pop()).toMatchObject({ size: MB, complete: true });
    }
    for (const sent of both(MB + 1)) {
      const { status, body } = await ask(port, { ...sent, url: "/long/list" });
      expect([status, JSON.parse(body).message]).toEqual([413, words(1024)]);
    }
    for (const other of [
      { url: "/long/list", method: "PUT" },
      { url: "/long/list/" },
      { url: "/long/List" },
      { url: "/long/list/more" },
      { url: "//long/list" },
      { url: "/long%2Flist" },
      { url: "/other?/long/list" },
    ]) {
      for (const sent of both(SIZE + 1)) {
        expect((await ask(port, { ...sent, ...other })).status, JSON.stringify(other)).toBe(413);
      }
    }
    expect(asked).toEqual([]);
  });

  it("takes a few of them at a time, and all others as before", async () => {
    const { port, heard } = await start({ routes, rest: 100 });
    const large = { url: "/long/list", stated: MB, pieces: [Buffer.alloc(SIZE + 1)] };
    const waiting = Array.from({ length: LARGER_AT_ONCE }, () => send(port, large));
    await heard(waiting);
    const { status, body } = await ask(port, large);
    expect([status, JSON.parse(body).code]).toEqual([503, "busy"]);
    expect((await ask(port, { url: "/long/list", stated: SIZE, pieces: [Buffer.alloc(SIZE)] })).status).toBe(200);
    expect((await ask(port, { url: "/", stated: 3, pieces: ["all"] })).status).toBe(200);

    // One leaves and one gets its answer: there is room for two.
    waiting[0]!.socket.destroy();
    waiting[1]!.socket.write(Buffer.alloc(MB - SIZE - 1));
    expect((await waiting[1]!.answer).status).toBe(200);
    for (let i = 0; i < 2; i++) {
      expect((await ask(port, { url: "/long/list", ...both(MB)[i] })).status).toBe(200);
    }
    for (const w of waiting) w.socket.destroy();
  });

  it("gets its places back from callers who leave behind a slower request of theirs", async () => {
    const { port, heard } = await start({ routes }, (req, res) => {
      if (req.url !== "/slow") res.end("done"); // the slow one waits for longer than its caller
    });
    const large = `POST /long/list HTTP/1.1\r\nhost: x\r\ncontent-length: ${MB}\r\n\r\n${"a".repeat(SIZE + 1)}`;
    const waiting = Array.from({ length: LARGER_AT_ONCE }, () => {
      const one = send(port, { url: "/slow", method: "GET", stated: 0, headers: { connection: "keep-alive" } });
      one.socket.write(large);
      return one;
    });
    await heard(waiting);
    const last = { url: "/long/list", ...both(MB)[0] };
    expect((await ask(port, last)).status).toBe(503);
    for (const w of waiting) w.socket.destroy();
    await vi.waitFor(async () => expect((await ask(port, last)).status).toBe(200), 4_000);
  });

  it("has no more places than before after callers have left", async () => {
    const { port, heard } = await start({ routes, rest: 100 });
    const large = { url: "/long/list", stated: MB, pieces: [Buffer.alloc(SIZE + 1)] };
    for (let round = 0; round < 2; round++) {
      const waiting = Array.from({ length: LARGER_AT_ONCE }, () => send(port, large));
      await heard(waiting);
      expect((await ask(port, large)).status).toBe(503);
      for (const w of waiting) w.socket.destroy();
      await vi.waitFor(async () => expect((await ask(port, { url: "/long/list", ...both(MB)[0] })).status).toBe(200), 4_000);
    }
  });

  it("leaves nothing behind on a connection that stays open", async () => {
    const listeners: number[] = [];
    const { port, connections } = await start({ routes }, (req, res) => {
      listeners.push(req.socket.listenerCount("close"));
      res.end();
    });
    const agent = new http.Agent({ keepAlive: true, maxSockets: 1 });
    for (const size of [0, 1, SIZE + 1, 1, SIZE + 1, 0]) {
      await new Promise((done, failed) => {
        const req = http.request({ port, agent, method: "POST", path: "/long/list" }, (res) => res.resume().on("end", done));
        req.on("error", failed).end(Buffer.alloc(size));
      });
    }
    agent.destroy();
    expect(connections).toHaveLength(1);
    // Only the ones that have a place are waited for.
    const [none = 0] = listeners;
    expect(listeners).toEqual([none, none, none + 1, none, none + 1, none]);
  });

  it("is a route of this app", () => {
    const table = require(path.join(app, "larger-bodies.cjs")) as Record<string, number>;
    for (const [name, most] of Object.entries(table)) {
      const [method, url] = name.split(" ");
      const file = path.join(app, "src/app", url!, "route.ts");
      expect(existsSync(file), file).toBe(true);
      expect(readFileSync(file, "utf8")).toMatch(new RegExp(`export (async function|const) ${method}\\b`));
      expect(most).toBeGreaterThan(SIZE);
    }
  });
});

describe("the server", () => {
  const preload = path.join(app, "request-size.cjs");
  const run = (script: string) =>
    spawnSync(process.execPath, ["-r", preload, "-e", script], { encoding: "utf8" });

  it("gets the size with every way to make one", () => {
    const { stdout, stderr } = run(`
      const http = require("http");
      const listener = (req, res) => res.end("the app");
      for (const args of [[listener], [{ keepAlive: true }, listener]]) {
        const server = http.createServer(...args).listen(0, "127.0.0.1", async () => {
          const { port } = server.address();
          const body = "a".repeat(${SIZE + 1});
          const res = await fetch("http://127.0.0.1:" + port, { method: "POST", body });
          console.log(res.status);
          server.close();
        });
      }`);
    expect(stderr).toBe("");
    expect(stdout).toBe("413\n413\n");
  });

  it("sees the length of a body behind any number of headers", () => {
    const { stdout } = run(`
      const server = require("http").createServer((req, res) => res.end("the app"));
      server.listen(0, "127.0.0.1", () => {
        const s = require("net").connect(server.address().port, "127.0.0.1");
        s.write("POST / HTTP/1.1\\r\\nhost: x\\r\\n" + "a:\\r\\n".repeat(2000));
        s.write("content-length: ${SIZE + 1}\\r\\n\\r\\n");
        s.once("data", (d) => {
          console.log(String(d).slice(0, 12));
          process.exit();
        });
      });`);
    expect(stdout).toBe("HTTP/1.1 413\n");
  });

  it("holds no body of callers who have left, also while a request of theirs still works", () => {
    const { stdout, stderr } = run(`
      require("v8").setFlagsFromString("--expose-gc");
      const gc = require("vm").runInNewContext("gc");
      const CALLERS = 40;
      const text = "GET / HTTP/1.1\\r\\nhost: x\\r\\n\\r\\nPOST / HTTP/1.1\\r\\nhost: x\\r\\ncontent-length: ${SIZE}\\r\\n\\r\\n" + "a".repeat(60_000);
      const held = () => (gc(), process.memoryUsage().arrayBuffers);
      const working = [];
      const server = require("http").createServer((req, res) => working.push([req, res]));
      const there = [];
      let left = 0;
      server.on("connection", (c) => there.push(c.on("close", () => left++)));
      server.listen(0, "127.0.0.1", () => {
        const before = held();
        const callers = Array.from({ length: CALLERS }, () => require("net").connect(server.address().port, "127.0.0.1"));
        for (const c of callers) c.write(text);
        let gone;
        setInterval(() => {
          if (there.filter((c) => c.bytesRead === text.length).length === CALLERS) for (const c of callers) c.destroy();
          if (left < CALLERS) return;
          gone ??= Date.now();
          const free = (held() - before) / CALLERS < 10_000;
          if (!free && Date.now() - gone < 2_000) return; // Node counts it out a moment later
          console.log(working.length, free);
          process.exit();
        }, 20);
      });`);
    expect(stderr).toBe("");
    expect(stdout).toBe("40 true\n");
  });

  it("does not start without its listener", () => {
    const { status, stderr } = run(`require("http").createServer()`);
    expect(status).not.toBe(0);
    expect(stderr).toContain("a server is made together with the listener for its requests");
  });

  it("is started with the size in the image and by `pnpm start`", () => {
    const dockerfile = readFileSync(path.join(app, "Dockerfile"), "utf8");
    expect(dockerfile).toContain("COPY --from=build /app/request-size.cjs /app/larger-bodies.cjs ./");
    expect(dockerfile).toMatch(/^CMD \["node", .*"-r", ".\/request-size.cjs", "server.js"\]$/m);
    const { scripts } = JSON.parse(readFileSync(path.join(app, "package.json"), "utf8"));
    expect(scripts.start).toBe("node -r ./request-size.cjs node_modules/next/dist/bin/next start");
  });

  it.each(["request-size.cjs", "src/test/request-size.test.ts"])("has the same %s in web and admin", (name) => {
    const [web, admin] = ["web", "admin"].map((a) => readFileSync(path.join(app, "..", a, name), "utf8"));
    expect(admin).toBe(web);
  });
});
