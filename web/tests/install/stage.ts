/**
 * Starts what an install link needs: build-gateway on an empty database, billing-svc with credit
 * for the maker, this website, and an edge with TLS in front of both, each on its own address as in public. The machine that builds is
 * this test: it gives a small app back. Who knows the machines (providers-svc) is a stand-in.
 *
 * Needs Go, psql's server in DATABASE_URL (a THROWAWAY one; the databases `journey_install` and
 * `journey_install_billing` are dropped) and scripts/with-s3.sh around it; `pnpm install --frozen-lockfile` and `pnpm build`
 * done in web/.
 */
import { execFileSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import http from "node:http";
import https from "node:https";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";

import postgres from "postgres";

import { eventually, layOut } from "../../../scripts/built-app.mjs";
import { freePort, onFreePorts } from "../../../scripts/free-port.mjs";
import { ledger } from "../journey/ledger";
import { Service } from "../journey/services";

const root = path.resolve(__dirname, "../../..");
const gateway = path.join(root, "coordinator/services/build-gateway");
const MAC = "00000000-0000-4000-8000-000000000001";

export type Stage = Awaited<ReturnType<typeof startStage>>;
export const startStage = () => onFreePorts(begin);

async function begin() {
  const s3 = process.env.BUILD_GATEWAY_TEST_S3_ENDPOINT;
  if (!s3) throw new Error("run this behind scripts/with-s3.sh");
  const tmp = mkdtempSync(path.join(tmpdir(), "install-"));
  const go = (args: string[], cwd: string) =>
    execFileSync("go", args, { cwd, env: { ...process.env, GOWORK: "off", CGO_ENABLED: "0" }, stdio: ["ignore", "pipe", "inherit"] });
  go(["build", "-o", path.join(tmp, "build-gateway"), "./cmd/build-gateway"], gateway);
  go(["build", "-o", path.join(tmp, "make-app"), "./internal/archive/apptest/make-app"], gateway);
  go(["build", "-o", path.join(tmp, "make-apk"), "./internal/apk/apktest/make-apk"], gateway);
  // Go brings a program that makes a certificate, into the folder where it runs.
  const goroot = go(["env", "GOROOT"], gateway).toString().trim();
  go(["run", path.join(goroot, "src/crypto/tls/generate_cert.go"), "--host=localhost", "--ecdsa-curve=P256"], tmp);
  const tls = { key: readFileSync(path.join(tmp, "key.pem")), cert: readFileSync(path.join(tmp, "cert.pem")) };

  const server = new URL(process.env.DATABASE_URL ?? "postgres://postgres:postgres@localhost:5432/postgres");
  const admin = postgres(server.href, { max: 1, onnotice: () => {} });
  await admin.unsafe("DROP DATABASE IF EXISTS journey_install WITH (FORCE)");
  await admin.unsafe("CREATE DATABASE journey_install");
  await admin.end();
  server.pathname = "/journey_install";
  const sql = postgres(server.href, { max: 1, onnotice: () => {} });

  const [builds, web, buildsEdge, webEdge] = await Promise.all([freePort(), freePort(), freePort(), freePort()]);
  const site = `https://localhost:${webEdge}`;
  const outside = `https://localhost:${buildsEdge}`;
  const secret = () => randomBytes(24).toString("hex");
  const [apiKey, dispatch, service] = [secret(), secret(), secret()];

  const billing = await ledger(tmp, "journey_install_billing", service);

  let macsKnown = true;
  const macs = http.createServer((req, res) => {
    const right = req.url === `/internal/v1/providers/${MAC}/build-trust` && req.headers.authorization === `Bearer ${service}`;
    if (!macsKnown || !right) return void res.writeHead(503).end();
    res.end(JSON.stringify({ trusted: true, trusted_at: "2026-01-02T03:04:05Z" }));
  });
  await new Promise<void>((listens) => macs.listen(0, "127.0.0.1", listens));

  const all = {
    billing: billing.service,
    builds: new Service("build-gateway", builds, { file: path.join(tmp, "build-gateway"), args: [], cwd: tmp }, {
      LISTEN_ADDR: `127.0.0.1:${builds}`,
      DATABASE_URL: server.href,
      ...billing.env,
      PROVIDERS_SVC_URL: `http://127.0.0.1:${(macs.address() as AddressInfo).port}`,
      BUILD_GATEWAY_STATIC_API_KEY: apiKey,
      BUILD_GATEWAY_DISPATCH_TOKEN: dispatch,
      BUILD_GATEWAY_S3_ENDPOINT: s3,
      BUILD_GATEWAY_S3_REGION: "us-east-1",
      BUILD_GATEWAY_S3_BUCKET: "builds",
      BUILD_GATEWAY_S3_ACCESS_KEY_ID: "test",
      BUILD_GATEWAY_S3_SECRET_ACCESS_KEY: "test-secret",
      BUILD_GATEWAY_INSTALL_BASE_URL: site,
      BUILD_GATEWAY_PUBLIC_BASE_URL: outside,
      BUILD_GATEWAY_ANDROID: "on",
    }, "/readyz"),
    // As it runs in public today: all that needs a sign-in leads to /beta.
    web: ((app) =>
      new Service("web", web, { file: process.execPath, args: app.args, cwd: app.site }, {
        PORT: String(web),
        HOSTNAME: "127.0.0.1",
        AUTH_URL: site,
        AUTH_TRUST_HOST: "true",
        AUTH_SECRET: secret(),
        IOGRID_BUILD_URL: outside,
        IOGRID_PRIVATE_BETA: "true",
      }, "/healthz"))(layOut(path.join(root, "web"), path.join(tmp, "web"))),
  };
  const front = await startEdge(tls, [[webEdge, web], [buildsEdge, builds]]);

  const stop = async () => {
    front.close();
    macs.close();
    await sql.end();
    await Promise.all(Object.values(all).map((s) => s.stop()));
    rmSync(tmp, { recursive: true, force: true });
  };
  try {
    await billing.start();
    await Promise.all([all.builds.start(), all.web.start()]);
  } catch (err) {
    await stop();
    throw err;
  }

  /** A call of the maker, of the Mac, or of the app that installs. */
  const call = async (method: string, address: string, body?: BodyInit, headers: Record<string, string> = {}) => {
    const key: Record<string, string> = address.startsWith("/internal") ? { "X-Iogrid-Dispatch-Token": dispatch } : { Authorization: `Bearer ${apiKey}` };
    const r = await fetch(all.builds.url + address, { method, body, headers: { ...key, ...headers } });
    if (!r.ok) throw new Error(`${method} ${address}: ${r.status} ${await r.text()}`);
    return r;
  };
  /** The row of the link in the database: what nobody can bring about in the time of a test. */
  const change = async (url: string, what: "expires_at = now() - interval '1 second'" | "kind = 'invitation'") => {
    const hash = createHash("sha256").update(new URL(url).hash.slice(1)).digest();
    const rows = await sql.unsafe(`UPDATE build_gateway_install_links SET ${what} WHERE reference_hash = $1 RETURNING id`, [hash]);
    if (rows.length !== 1) throw new Error(`${rows.length} links changed`);
  };
  const sha256 = (file: Buffer) => createHash("sha256").update(file).digest("hex");

  /** A build that has ended, with this one result. */
  const finished = async (order: object, result: string, file: Buffer) => {
    const all = { git_url: "https://example.com/app.git", git_ref: "main", build_command: "make", ...order };
    const { build_id: id } = (await (await call("POST", "/v1/builds", JSON.stringify(all))).json()) as { build_id: string };
    const status = (state: string) => call("POST", `/internal/v1/builds/${id}/status`, JSON.stringify({ status: state, provider_id: MAC }));
    await status("running");
    await call("PUT", `/internal/v1/builds/${id}/artifacts/${result}`, file, {
      "X-Iogrid-Sha256": sha256(file),
      "X-Iogrid-Given-Back": "0",
      "X-Iogrid-Provider-Id": MAC,
      "X-Iogrid-Attempt-Id": "a",
    });
    await status("succeeded");
    return id;
  };

  /** A link to the app of a build, as its maker gets it. */
  const linkTo = async (id: string) => {
    const links = `/v1/builds/${id}/install-links`;
    const made = await eventually("the file for the phone", async () => {
      const r = await call("POST", links);
      return r.status === 201 && ((await r.json()) as { link: string; expires_at: string });
    });
    const url = made.link;
    return {
      url,
      until: new Date(made.expires_at),
      reference: new URL(url).hash.slice(1),
      /** What the app that installs does. */
      use: async () => (await call("POST", "/v1/installs", JSON.stringify({ reference: new URL(url).hash.slice(1) }))).status,
      takeBack: () => call("DELETE", links),
      expire: () => change(url, "expires_at = now() - interval '1 second'"),
      /** The same link for an app of somebody else. The server does not make this kind yet, but it knows it. */
      share: async () => {
        await change(url, "kind = 'invitation'");
        return url.replace("/install/b#", "/install/i#");
      },
    };
  };

  /** A finished build of an app for Android that nobody has signed, and a folder with what it returned. */
  const unsigned = async (name: string, packageName: string, megabytes = 1) => {
    const folder = path.join(tmp, packageName);
    mkdirSync(folder);
    execFileSync(path.join(tmp, "make-apk"), [folder, name, packageName, "1.4.0", String(megabytes)]);
    const app = readFileSync(path.join(folder, "unsigned.apk"));
    const id = await finished({ platform: "android", build_command: "./gradlew assembleRelease" }, "app-release-unsigned.apk", app);
    return { id, folder };
  };

  return {
    ...all,
    site,
    outside,
    apiKey,
    unsigned,
    front,
    stop,
    log: () => Object.values(all).map((s) => `──── ${s.name}\n${s.log()}`).join("\n"),
    /** Whether anybody can say which Macs are trusted. If not, build-gateway answers 503. */
    knowsMacs: (yes: boolean) => void (macsKnown = yes),

    /** A finished build of an app for iPhones, and a link to it as its maker gets it. */
    async link(name: string, bundleId: string, { version = "1.0", megabytes = 1 } = {}) {
      const app = execFileSync(path.join(tmp, "make-app"), [name, bundleId, version, String(megabytes)], { maxBuffer: 1 << 30 });
      return linkTo(await finished({ artifact_paths: ["build/*"] }, "App.xcarchive.zip", app));
    },

    /**
     * The same for Android. The build knows no key: its maker signs the app and sends it back. A
     * test version is signed in the build, as Gradle does it.
     */
    async android(name: string, packageName: string, { megabytes = 1, test = false } = {}) {
      if (test) {
        const folder = path.join(tmp, packageName);
        mkdirSync(folder);
        execFileSync(path.join(tmp, "make-apk"), [folder, name, packageName, "1.4.0", String(megabytes), "test"]);
        const file = readFileSync(path.join(folder, "signed.apk"));
        return { ...(await linkTo(await finished({ platform: "android", build_command: "./gradlew assembleDebug" }, "app-debug.apk", file))), file };
      }
      const { id, folder } = await unsigned(name, packageName, megabytes);
      const signed = readFileSync(path.join(folder, "signed.apk"));
      const early = await call("POST", `/v1/builds/${id}/install-links`).then(() => "a link", String);
      if (!early.includes("409") || !early.includes("not_signed")) throw new Error(`a link for an app without a signature: ${early}`);
      await call("PUT", `/v1/builds/${id}/signed/app-release-unsigned.apk`, signed, { "X-Iogrid-Sha256": sha256(signed) });
      return { ...(await linkTo(id)), file: signed };
    },
  };
}

/** Stands in for the public edge. It writes down what goes through, as a log on the way could. */
async function startEdge(tls: { key: Buffer; cert: Buffer }, ways: [from: number, to: number][]) {
  const state = {
    /** All that somebody on the way sees of the requests, but for their bodies. */
    seen: [] as string[],
    /** What becomes of the calls to build-gateway. */
    builds: "pass" as "pass" | "slow" | "cut" | "nobody there",
    close: () => {},
  };
  const servers = ways.map(([, to], i) =>
    https.createServer(tls, (req, res) => {
      state.seen.push(`${req.method} ${req.url} ${JSON.stringify(req.headers)}`);
      const mood = i === 1 ? state.builds : "pass";
      if (mood === "cut") return void req.socket.destroy();
      if (mood === "nobody there") return void res.writeHead(503, { "content-type": "text/plain" }).end("no available server\n");
      setTimeout(() => {
        const headers = { ...req.headers, "x-forwarded-proto": "https" };
        const up = http.request({ host: "127.0.0.1", port: to, method: req.method, path: req.url, headers }, (r) => {
          res.writeHead(r.statusCode!, r.headers);
          r.pipe(res);
        });
        up.on("error", () => res.writeHead(502).end());
        req.pipe(up);
      }, mood === "slow" ? 700 : 0);
    }),
  );
  await Promise.all(
    servers.map((s, i) => new Promise<void>((listens, fails) => s.once("error", fails).listen(ways[i]![0], "127.0.0.1", listens))),
  );
  state.close = () => servers.forEach((s) => (s.closeAllConnections(), s.close()));
  return state;
}
