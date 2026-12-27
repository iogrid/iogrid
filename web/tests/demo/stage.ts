/**
 * Starts what a demo in the browser needs: build-gateway and demo-gateway on an empty
 * database, billing-svc with credit for the maker, this website, and an edge in front of the two
 * services. The Mac is this test: it takes the order, and runs its script with the made-up device in a folder.
 *
 * Needs Go, psql's server in DATABASE_URL (a THROWAWAY one; the databases `journey_demo` and
 * `journey_demo_billing` are dropped), scripts/with-s3.sh around it, tar and python3; `pnpm install
 * --frozen-lockfile` and `pnpm build` done in web/.
 */
import { execFileSync, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import postgres from "postgres";

import { eventually, layOut } from "../../../scripts/built-app.mjs";
import { freePort, onFreePorts } from "../../../scripts/free-port.mjs";
import { ledger } from "../journey/ledger";
import { Service } from "../journey/services";

const root = path.resolve(__dirname, "../../..");
const services = path.join(root, "coordinator/services");

export type Stage = Awaited<ReturnType<typeof startStage>>;

/** What is there already: a website, and what build-gateway has to know of the ledger and of the owners of Macs. */
interface Around {
  site: string;
  ledger: Record<string, string>;
}
/** The Mac of these tests. It has no owner. */
const MAC = "00000000-0000-4000-8000-00000000000a";

/** `inner`: the direct way takes the addresses of this machine. Without it, it needs real STUN servers. */
export const startStage = (settings: Record<string, string> = {}, inner = true) => onFreePorts(() => begin(settings, inner));
/** Only the two services for phones, beside an installation that is there. */
export const startPhones = (around: Around, settings: Record<string, string> = {}) => onFreePorts(() => begin(settings, true, around));

/** This website as in its image. It takes `outside` for the address of the two services. */
function website(port: number, tmp: string, outside: string, settings: Record<string, string> = {}) {
  const { site: cwd, args } = layOut(path.join(root, "web"), path.join(tmp, "web"));
  return new Service("web", port, { file: process.execPath, args, cwd }, {
    PORT: String(port),
    HOSTNAME: "127.0.0.1",
    AUTH_URL: `http://localhost:${port}`,
    AUTH_TRUST_HOST: "true",
    AUTH_SECRET: (process.env.AUTH_SECRET ??= randomBytes(24).toString("hex")), // a test that signs somebody in needs it too
    DATABASE_URL: "postgres://nobody@127.0.0.1:9/none", // a page of a signed-in person needs the settings, and here never the database
    IOGRID_BUILD_URL: outside,
    ...settings,
  }, "/healthz");
}

/** Only the website, for a test that stands in for all the rest. It needs `pnpm build`, and nothing else. */
export const startWebsite = (outside: string, settings: Record<string, string> = {}) =>
  onFreePorts(async () => {
    const tmp = mkdtempSync(path.join(tmpdir(), "demo-"));
    const port = await freePort();
    const web = website(port, tmp, outside, settings);
    const stop = async () => {
      await web.stop();
      rmSync(tmp, { recursive: true, force: true });
    };
    await web.start().catch(async (err: unknown) => {
      await stop();
      throw err;
    });
    return { site: `http://localhost:${port}`, log: () => web.log(), stop };
  });

async function begin(settings: Record<string, string>, inner: boolean, around?: Around) {
  const s3 = process.env.BUILD_GATEWAY_TEST_S3_ENDPOINT;
  if (!s3) throw new Error("run this behind scripts/with-s3.sh");
  const tmp = mkdtempSync(path.join(tmpdir(), "demo-"));
  const program = (folder: string, pkg: string, to: string) =>
    execFileSync("go", ["build", ...(inner ? ["-tags", "demo_inner"] : []), "-o", to, pkg], {
      cwd: path.join(root, folder),
      env: { ...process.env, GOWORK: "off", CGO_ENABLED: "0" },
      stdio: "inherit",
    });
  program("coordinator/services/build-gateway", "./cmd/build-gateway", path.join(tmp, "build-gateway"));
  program("coordinator/services/demo-gateway", "./cmd/demo-gateway", path.join(tmp, "demo-gateway"));

  const kit = path.join(tmp, "kit");
  mkdirSync(kit);
  program("demo-device", "./internal/made-up-device", path.join(kit, "made-up-device"));
  for (const f of ["run.sh", "recording.bin"]) copyFileSync(path.join(services, "demo-gateway/testdata", f), path.join(kit, f));
  execFileSync("tar", ["-czf", path.join(tmp, "kit.tar.gz"), "-C", kit, "."]);

  mkdirSync(path.join(tmp, "Shop.app"));
  writeFileSync(path.join(tmp, "Shop.app/Info.plist"), "<plist><array><string>iPhoneSimulator</string></array></plist>");
  writeFileSync(path.join(tmp, "Shop.app/Shop"), "a program");
  execFileSync("python3", ["-m", "zipfile", "-c", "Shop.app.zip", "Shop.app"], { cwd: tmp });
  program("coordinator/services/build-gateway", "./internal/apk/apktest/make-apk", path.join(tmp, "make-apk"));
  execFileSync(path.join(tmp, "make-apk"), [tmp, "Shop", "com.example.shop", "1.4.0", "0"]);
  // Another app than the one above, for a phone that has several.
  const another = path.join(tmp, "another");
  mkdirSync(another);
  execFileSync(path.join(tmp, "make-apk"), [another, "Cinema", "com.example.cinema", "2.0.0", "0"]);
  const results = {
    ios: { order: { artifact_paths: ["build/*.app"] }, name: "Shop.app.zip", app: readFileSync(path.join(tmp, "Shop.app.zip")) },
    // As a build without a key returns it: the machine of a demo signs it for itself.
    android: { order: { platform: "android" }, name: "app-release-unsigned.apk", app: readFileSync(path.join(tmp, "unsigned.apk")) },
  };

  const db = new URL(process.env.DATABASE_URL ?? "postgres://postgres:postgres@localhost:5432/postgres");
  const sql = postgres(db.href, { max: 1, onnotice: () => {} });
  await sql.unsafe("DROP DATABASE IF EXISTS journey_demo WITH (FORCE)");
  await sql.unsafe("CREATE DATABASE journey_demo");
  await sql.end();
  db.pathname = "/journey_demo";
  const orders = postgres(db.href, { max: 1, onnotice: () => {} });

  const [builds, demos, pods, web, edge] = await Promise.all([freePort(), freePort(), freePort(), freePort(), freePort()]);
  const site = around?.site ?? `http://localhost:${web}`;
  const outside = `http://127.0.0.1:${edge}`;
  const token = randomBytes(24).toString("hex");
  const dispatch = randomBytes(24).toString("hex");
  const apiKey = randomBytes(24).toString("hex");
  const billing = around ? undefined : await ledger(tmp, "journey_demo_billing", randomBytes(24).toString("hex"));
  const run = (name: string, port: number, env: Record<string, string>) =>
    new Service(name, port, { file: path.join(tmp, name), args: [], cwd: tmp }, { LISTEN_ADDR: `127.0.0.1:${port}`, DEMO_GATEWAY_TOKEN: token, ...env }, "/readyz");
  const all = {
    // Without WORKLOADS_SVC_URL no Mac gets an order by itself: this test takes them.
    builds: run("build-gateway", builds, {
      DATABASE_URL: db.href,
      ...(around?.ledger ?? billing!.env),
      BUILD_GATEWAY_STATIC_API_KEY: apiKey,
      BUILD_GATEWAY_DISPATCH_TOKEN: dispatch,
      BUILD_GATEWAY_SECRETS_KEY: randomBytes(32).toString("hex"),
      BUILD_GATEWAY_S3_ENDPOINT: s3,
      BUILD_GATEWAY_S3_REGION: "us-east-1",
      BUILD_GATEWAY_S3_BUCKET: "builds",
      BUILD_GATEWAY_S3_ACCESS_KEY_ID: "test",
      BUILD_GATEWAY_S3_SECRET_ACCESS_KEY: "test-secret",
      BUILD_GATEWAY_DEMOS: "on",
      BUILD_GATEWAY_DEMO_PAGE_URL: `${site}/demo`,
      BUILD_GATEWAY_DEMO_DEVICE_URL: outside.replace("http", "ws"),
      BUILD_GATEWAY_DEMO_KIT: path.join(tmp, "kit.tar.gz"),
      BUILD_GATEWAY_DEMO_STUN: "stun.invalid:3478", // nobody outside is asked
      BUILD_GATEWAY_ANDROID: "on",
      BUILD_GATEWAY_DEMO_KIT_ANDROID: path.join(tmp, "kit.tar.gz"),
      ...settings,
    }),
    demos: run("demo-gateway", demos, {
      POD_IP: "127.0.0.1",
      DEMO_GATEWAY_PODS_ADDR: `127.0.0.1:${pods}`,
      BUILD_GATEWAY_URL: `http://127.0.0.1:${builds}`,
      DEMO_GATEWAY_ORIGINS: site,
    }),
    ...(around ? {} : { billing: billing!.service, web: website(web, tmp, outside) }),
  };
  const front = await startEdge(edge, { builds, demos });

  /** A call of the maker, or of workloads-svc for a Mac. */
  const call = async (method: string, address: string, body?: BodyInit, headers: Record<string, string> = {}) => {
    const key: Record<string, string> = address.startsWith("/internal")
      ? { "X-Iogrid-Dispatch-Token": dispatch }
      : { Authorization: `Bearer ${apiKey}` };
    const r = await fetch(all.builds.url + address, { method, body, headers: { ...key, ...headers } });
    if (!r.ok) throw new Error(`${method} ${address}: ${r.status} ${await r.text()}`);
    return r;
  };
  const status = (id: string, state: string, code = 0) =>
    call("POST", `/internal/v1/builds/${id}/status`, JSON.stringify({ status: state, provider_id: MAC, exit_code: code }));

  const stop = async () => {
    front.close();
    await orders.end({ timeout: 1 });
    await Promise.all(Object.values(all).map((s) => s.stop()));
    rmSync(tmp, { recursive: true, force: true });
  };
  try {
    await billing?.start();
    await all.builds.start();
    await Promise.all([all.demos.start(), all.web?.start()]);
  } catch (err) {
    await stop();
    throw err;
  }

  const taken = new Set<string>();
  return {
    ...all,
    site,
    outside,
    /** What was asked of the edge, without what is in it. */
    asked: front.asked,
    /** What becomes of the visitors' connections: broken, or dead without a word to either end. */
    lines: front.lines,
    /** The apps in it: as a build returns them. */
    apps: { ios: results.ios.app, android: results.android.app, another: readFileSync(path.join(another, "unsigned.apk")) },
    stop,
    log: () => Object.values(all).map((s) => `──── ${s.name}\n${s.log()}`).join("\n"),

    /** A finished build for the simulator or for Android, and a link to it, with the limits that its maker sets. */
    async link(platform: keyof typeof results = "ios", own: { idle_seconds?: number } = {}): Promise<string> {
      const { name, app } = results[platform];
      const order = { git_url: "https://example.com/app.git", git_ref: "main", build_command: "make", ...results[platform].order };
      const { build_id: id } = (await (await call("POST", "/v1/builds", JSON.stringify(order))).json()) as { build_id: string };
      taken.add(id);
      await status(id, "running");
      await call("PUT", `/internal/v1/builds/${id}/artifacts/${name}`, app, { "X-Iogrid-Sha256": createHash("sha256").update(app).digest("hex") });
      await status(id, "succeeded");
      const link = (await (await call("POST", `/v1/builds/${id}/demo-links`, JSON.stringify(own))).json()) as { url: string };
      return link.url;
    },

    /** The Mac takes the next order, and runs its script until the end. `owner`: what he has set on it. */
    async mac(owner: Record<string, string> = {}) {
      type Order = { id: string; status: string };
      let order: Order | undefined;
      let job = { env: {} as Record<string, string>, secrets: {} as Record<string, string>, source_sha256: "" };
      await eventually("the order of a demo", async () => {
        // From the table: no key sees the machine of a phone of "My phones" (ADR 0013).
        const list = await orders<Order[]>`
          SELECT id, status FROM build_gateway_builds WHERE job->>'source' IS DISTINCT FROM 'device' ORDER BY submitted_at DESC`;
        // Like workloads-svc: no Mac hears of an order before its credit is reserved, which takes a moment.
        const notForAMac = ["awaiting_credit", "succeeded", "failed", "cancelled", "timed_out", "rejected"];
        order = list.find((b) => !taken.has(b.id) && !notForAMac.includes(b.status));
        if (!order) return false;
        job = (await (await call("GET", `/internal/v1/builds/${order.id}/job`)).json()) as typeof job;
        return Boolean(job.source_sha256); // before that the source is on its way
      });
      const id = order!.id;
      taken.add(id);
      const dir = path.join(tmp, `vm-${id}`);
      mkdirSync(dir);
      const source = await (await call("GET", `/internal/v1/builds/${id}/source`)).arrayBuffer();
      writeFileSync(`${dir}.tar.gz`, Buffer.from(source));
      execFileSync("tar", ["-xzf", `${dir}.tar.gz`, "-C", dir]);
      await status(id, "running");
      await sleep(1500); // the machine starts
      const child = spawn("bash", ["demo/run.sh"], { cwd: dir, env: { ...process.env, ...owner, ...job.env, ...job.secrets } });
      let said = "";
      child.stdout.on("data", (d) => (said += d));
      child.stderr.on("data", (d) => (said += d));
      const ended = new Promise<number>((done) => child.once("exit", (code) => done(code ?? -1)));
      void ended.then((code) => {
        if (code !== 0) console.log(`the device ended with ${code}:\n${said}`); // the page only says that it is gone
        status(id, code === 0 ? "succeeded" : "failed", code).catch(() => {});
      });
      return { ended, signal: (s: NodeJS.Signals) => child.kill(s), said: () => said, key: job.secrets.DEMO_DEVICE_KEY! };
    },
  };
}

/** Stands in for the public edge: two services on one address, told apart by the path. */
async function startEdge(port: number, to: { builds: number; demos: number }) {
  const asked: string[] = [];
  const target = (url: string) => (/^\/v1\/demos\/[^/]+\/(view|device)$/.test(url) ? to.demos : to.builds);
  const server = http.createServer((req, res) => {
    asked.push(`${req.method} ${req.url}`);
    const up = http.request({ host: "127.0.0.1", port: target(req.url!), method: req.method, path: req.url, headers: req.headers }, (r) => {
      res.writeHead(r.statusCode!, r.headers);
      r.pipe(res);
    });
    up.on("error", () => res.writeHead(502).end());
    req.pipe(up);
  });
  const open = new Set<net.Socket>();
  const visitors = new Set<{ a: net.Socket; b: net.Socket }>();
  const machines = new Set<net.Socket>();
  let machine = true;
  /** Visitors who come while nobody is let in: they wait at the door, and hear nothing. */
  let waiting: (() => void)[] | undefined;
  server.on("upgrade", (req, a: net.Socket, head: Buffer) => {
    if (waiting && req.url!.endsWith("/view")) return void waiting.push(() => a.destroyed || goes(req, a, head));
    goes(req, a, head);
  });
  const goes = (req: http.IncomingMessage, a: net.Socket, head: Buffer) => {
    if (req.url!.endsWith("/device")) {
      if (!machine) return void a.end("HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n");
      machines.add(a);
      a.on("close", () => machines.delete(a));
    }
    asked.push(`${req.method} ${req.url}`);
    const b = net.connect(target(req.url!), "127.0.0.1", () => {
      const lines = req.rawHeaders.reduce((s, v, i) => s + v + (i % 2 ? "\r\n" : ": "), "");
      b.write(`${req.method} ${req.url} HTTP/1.1\r\n${lines}\r\n`);
      b.write(head);
      a.pipe(b).pipe(a);
    });
    const line = { a, b };
    if (req.url!.endsWith("/view")) visitors.add(line);
    a.on("close", () => visitors.delete(line));
    for (const s of [a, b]) {
      open.add(s);
      s.on("error", () => (a.destroy(), b.destroy()));
      s.on("close", () => (a.destroy(), b.destroy(), open.delete(s)));
    }
  };
  await new Promise<void>((listens, fails) => server.once("error", fails).listen(port, "127.0.0.1", listens));
  return {
    asked,
    lines: {
      cut: () => visitors.forEach(({ a }) => a.destroy()),
      /** Whether a visitor who comes gets to the relay. */
      visitor(to: boolean) {
        const all = waiting ?? [];
        waiting = to ? undefined : all;
        if (to) all.forEach((goes) => goes());
      },
      /** Whether the machines have a line to the relay. */
      machine(to: boolean) {
        machine = to;
        if (!to) machines.forEach((a) => a.destroy());
      },
      die: () => visitors.forEach(({ a, b }) => (a.unpipe(b), b.unpipe(a), a.pause(), b.pause())),
    },
    close() {
      open.forEach((s) => s.destroy());
      server.closeAllConnections();
      server.close();
    },
  };
}
