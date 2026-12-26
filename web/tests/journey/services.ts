/**
 * Starts the real services, web and admin together, each on an empty database.
 *
 * Needs Go, psql and curl; `pnpm install` and `pnpm build`
 * done in web/ and in admin/; a THROWAWAY PostgreSQL in DATABASE_URL, whose user may create databases (the databases
 * `journey_*` there are dropped), and a throwaway Valkey in REDIS_URL.
 */
import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { generateKeyPairSync, randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

import type { Page } from "@playwright/test";
import postgres from "postgres";

import { layOut, startMailServer } from "../../../scripts/built-app.mjs";
import { freePort, isFree, onFreePorts } from "../../../scripts/free-port.mjs";

const root = path.resolve(__dirname, "../../..");

/** One process that can be stopped and started again at the same address. */
export class Service {
  private child?: ChildProcess;
  private out = "";

  constructor(
    readonly name: string,
    readonly port: number,
    readonly command: { file: string; args: string[]; cwd: string },
    readonly env: Record<string, string>,
    private readonly ready: string,
  ) {}

  get url() {
    return `http://127.0.0.1:${this.port}`;
  }

  /** `changed` settings hold until the next start. */
  async start(changed: Record<string, string> = {}) {
    // Else the answer below could be somebody else's.
    if (!(await isFree(this.port))) throw new Error(`${this.name}: address already in use: ${this.url}`);
    const { file, args, cwd } = this.command;
    const child = spawn(file, args, {
      cwd,
      env: { PATH: process.env.PATH ?? "", HOME: cwd, NODE_ENV: "production", ...this.env, ...changed },
    });
    this.child = child;
    let ended = false;
    child.once("close", () => (ended = true)); // after its last words
    child.stdout.on("data", (d) => (this.out += d));
    child.stderr.on("data", (d) => (this.out += d));
    for (const end = Date.now() + 60_000; ; await sleep(100)) {
      const answer = await fetch(this.url + this.ready, { signal: AbortSignal.timeout(5_000) }).catch(() => undefined);
      if (answer?.ok && child.exitCode === null) return;
      if (ended || Date.now() > end) {
        throw new Error(`${this.name} did not get ready:\n${this.log()}`);
      }
    }
  }

  /** `SIGTERM` is what a pod gets in a roll-out. */
  async stop(signal: NodeJS.Signals = "SIGKILL") {
    const child = this.child;
    if (!child || child.exitCode !== null || child.signalCode) return;
    const gone = new Promise((r) => child.once("exit", r));
    child.kill(signal);
    await gone;
  }

  /** Runs a program beside it, as an operator does in its pod, and returns what it says. */
  run([file, ...args]: [string, ...string[]], changed: Record<string, string> = {}) {
    const env = { PATH: process.env.PATH ?? "", ...this.env, ...changed };
    return execFileSync(file, args, { cwd: this.command.cwd, env: { NODE_ENV: "production", ...env }, encoding: "utf8" });
  }

  log(lines = 40) {
    return this.out.trimEnd().split("\n").slice(-lines).join("\n");
  }
}

/** Opens a sign-in link of the website and presses the button on its page. */
export async function openLink(page: Page, link: string) {
  await page.goto(link);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL((url) => !url.pathname.startsWith("/api/auth/callback/"));
}

export type Installation = Awaited<ReturnType<typeof startInstallation>>;

/** How many mails with a sign-in link one address gets in an hour here. */
export const LINKS_AN_HOUR = 8;

export async function startInstallation(administrators: string[]) {
  const tmp = mkdtempSync(path.join(tmpdir(), "journey-"));
  const bin = path.join(tmp, "bin");
  const go = ["identity", "providers", "billing", "workloads", "vpn", "antiabuse"].map((s) => `${s}-svc`);
  for (const name of [...go, "build-gateway", "gateway-bff"]) {
    execFileSync("go", ["build", "-o", path.join(bin, name), `./cmd/${name}`], {
      cwd: path.join(root, "coordinator/services", name),
      env: { ...process.env, GOWORK: "off" },
      stdio: "inherit",
    });
  }

  // Ping itself is not here, but a stand-in with the calls that we make.
  execFileSync("go", ["build", "-o", path.join(bin, "ping"), "./internal/ping/pingtest/standin"], {
    cwd: path.join(root, "coordinator/services/billing-svc"),
    env: { ...process.env, GOWORK: "off" },
    stdio: "inherit",
  });
  const pingFiles = path.join(tmp, "ping-files");
  mkdirSync(pingFiles);

  const server = new URL(process.env.DATABASE_URL ?? "postgres://postgres:postgres@localhost:5432/postgres");
  const redis = process.env.REDIS_URL ?? "redis://localhost:6379/0";
  const sql = postgres(server.href, { max: 1, onnotice: () => {} });
  const databases: Record<string, string> = {};
  for (const name of [...go.map((s) => s.replace("-svc", "")), "builds", "web", "admin"]) {
    await sql.unsafe(`DROP DATABASE IF EXISTS journey_${name} WITH (FORCE)`);
    await sql.unsafe(`CREATE DATABASE journey_${name}`);
    const url = new URL(server.href);
    url.pathname = `/journey_${name}`;
    databases[name] = url.href;
  }
  await sql.end();
  const db = (name: string) => databases[name]!;

  const keys = generateKeyPairSync("rsa", {
    modulusLength: 2048,
    publicKeyEncoding: { type: "spki", format: "pem" },
    privateKeyEncoding: { type: "pkcs8", format: "pem" },
  });
  writeFileSync(path.join(tmp, "jwt.key"), keys.privateKey, { mode: 0o600 });
  writeFileSync(path.join(tmp, "jwt.pub"), keys.publicKey);

  // It offers a login and refuses every one, like many a relay in a cluster.
  const mail = await startMailServer();
  const token = randomBytes(24).toString("hex");
  const dispatch = randomBytes(24).toString("hex");

  // The website has two replicas; only the first is at its public address.
  const built = {
    web: layOut(path.join(root, "web"), path.join(tmp, "web")),
    "web-2": layOut(path.join(root, "web"), path.join(tmp, "web-2")),
    admin: layOut(path.join(root, "admin"), path.join(tmp, "admin")),
  };
  const secrets = { web: randomBytes(24).toString("hex"), admin: randomBytes(24).toString("hex") };
  const names = [...go, "build-gateway", "gateway-bff", "web", "web-2", "admin", "ping"] as const;
  const begin = async () => {
    const ports: Record<string, number> = {};
    for (const name of names) ports[name] = await freePort();
    const at = (name: string) => `http://127.0.0.1:${ports[name]}`;
    const site = (name: string) => `http://localhost:${ports[name]}`;

    const service = (name: string, env: Record<string, string>) =>
      new Service(
        name,
        ports[name]!,
        { file: path.join(bin, name), args: [], cwd: tmp },
        { LISTEN_ADDR: `127.0.0.1:${ports[name]}`, IOGRID_SERVICE_TOKEN: token, ...env },
        "/readyz",
      );
    const app = (name: "web" | "admin", env: Record<string, string>, replica: keyof typeof built = name) => {
      const { site: cwd, args } = built[replica];
      return new Service(
        replica,
        ports[replica]!,
        { file: process.execPath, args, cwd },
        {
          PORT: String(ports[replica]),
          HOSTNAME: "127.0.0.1",
          AUTH_URL: site(name),
          AUTH_TRUST_HOST: "true",
          AUTH_SECRET: secrets[name],
          DATABASE_URL: db(name),
          EMAIL_SERVER_HOST: "127.0.0.1",
          EMAIL_SERVER_PORT: String(mail.port),
          EMAIL_FROM: "no-reply@example.org",
          IOGRID_SERVICE_TOKEN: token,
          IOGRID_GATEWAY_BFF_URL: at("gateway-bff"),
          IOGRID_IDENTITY_SVC_URL: at("identity-svc"),
          ...env,
        },
        "/healthz",
      );
    };

    const services = {
      identity: service("identity-svc", {
        BASE_URL: at("identity-svc"),
        DATABASE_URL: db("identity"),
        REDIS_URL: redis,
        JWT_PRIVATE_KEY_PATH: path.join(tmp, "jwt.key"),
        JWT_PUBLIC_KEY_PATH: path.join(tmp, "jwt.pub"),
        SMTP_HOST: "127.0.0.1",
        SMTP_PORT: String(mail.port),
        SMTP_STARTTLS: "false",
        GOOGLE_CLIENT_ID: "not-used",
        GOOGLE_CLIENT_SECRET: "not-used",
        ALLOWED_RETURN_HOSTS: "localhost",
        MAGIC_LINK_PER_EMAIL_PER_HOUR: String(LINKS_AN_HOUR),
      }),
      providers: service("providers-svc", { DATABASE_URL: db("providers") }),
      billing: service("billing-svc", {
        DATABASE_URL: db("billing"),
        WEB_BASE_URL: site("web"),
        DAILY_PAYOUT_ENABLED: "false",
        IOGRID_PING_URL: at("ping"),
        IOGRID_PING_WALLET: "TheWaLLetofThisShop111111111111111111111111", // Wallet of the stand-in
        IOGRID_PING_DIR: pingFiles,
        IOGRID_PING_SIMULATED: "true", // nobody pays at the stand-in
        IOGRID_PING_CONNECT: "cash://connect",
        IOGRID_PAYOUTS: "devnet", // approved here; no payout-svc runs, so a test says what the chain did
        IOGRID_WALLET_WAIT: "1s",
        IOGRID_SEND_AGE: "1s",
        IDENTITY_SVC_URL: at("identity-svc"),
        PROVIDERS_SVC_URL: at("providers-svc"),
        IOGRID_EARNING_AGE: "1s",
      }),
      workloads: service("workloads-svc", {
        DATABASE_URL: db("workloads"),
        PROVIDERS_SVC_URL: at("providers-svc"),
        FORWARDER_LISTEN_ADDR: `127.0.0.1:${await freePort()}`,
      }),
      vpn: service("vpn-svc", {
        DATABASE_URL: db("vpn"),
        BILLING_SVC_URL: at("billing-svc"),
        PROVIDERS_SVC_URL: at("providers-svc"),
        STUN_LISTEN_ADDR: "127.0.0.1:0",
      }),
      antiabuse: service("antiabuse-svc", {
        AUDIT_POSTGRES_DSN: db("antiabuse"),
        REDIS_URL: redis,
        BLOCK_DOMAINS: "blocked.example.org",
      }),
      // Nobody uploads anything here, so its object store is not there.
      builds: service("build-gateway", {
        DATABASE_URL: db("builds"),
        BILLING_SVC_URL: at("billing-svc"),
        BUILD_GATEWAY_DISPATCH_TOKEN: dispatch,
        BUILD_GATEWAY_REAP_INTERVAL: "0",
        BUILD_GATEWAY_S3_ENDPOINT: "http://127.0.0.1:1",
        BUILD_GATEWAY_S3_REGION: "test",
        BUILD_GATEWAY_S3_BUCKET: "test",
        BUILD_GATEWAY_S3_ACCESS_KEY_ID: "test",
        BUILD_GATEWAY_S3_SECRET_ACCESS_KEY: "test",
      }),
      gateway: service("gateway-bff", {
        IDENTITY_SVC_URL: at("identity-svc"),
        PROVIDERS_SVC_URL: at("providers-svc"),
        WORKLOADS_SVC_URL: at("workloads-svc"),
        ANTIABUSE_SVC_URL: at("antiabuse-svc"),
        BILLING_SVC_URL: at("billing-svc"),
        BUILD_GATEWAY_URL: at("build-gateway"),
        VPN_SVC_URL: at("vpn-svc"),
        JWKS_URL: `${at("identity-svc")}/v1/.well-known/jwks.json`,
      }),
      ping: service("ping", { EVENTS: `${at("gateway-bff")}/api/v1/webhooks/ping`, DIR: pingFiles }),
      web: app("web", {}),
      web2: app("web", {}, "web-2"),
      admin: app("admin", {
        IOGRID_ADMIN_HOST: "localhost",
        IOGRID_ADMIN_EMAILS: administrators.join(","),
        IOGRID_PROVIDERS_RPC_URL: at("providers-svc"),
      }),
    };
    const all = Object.values(services);
    const stopAll = () => Promise.all(all.map((s) => s.stop()));
    try {
      // identity-svc first: gateway-bff takes the public keys from it.
      await services.identity.start();
      await Promise.all(all.filter((s) => s !== services.identity).map((s) => s.start()));
    } catch (err) {
      await stopAll();
      throw err;
    }
    return {
      ...services,
      /** What a service shows to another one. */
      token,
      /** The addresses that a browser uses. */
      webUrl: site("web"),
      adminUrl: site("admin"),
      stopAll,
      /** What the services said last, for a test that failed. */
      log: () => all.map((s) => `──── ${s.name}\n${s.log()}`).join("\n"),
    };
  };

  const end = () => {
    mail.close();
    rmSync(tmp, { recursive: true, force: true });
  };
  const { stopAll, ...running } = await onFreePorts(begin).catch((err) => {
    end();
    throw err;
  });

  return {
    ...running,
    /** The folder with the two files that billing-svc has from Ping. */
    pingFiles,
    mail,
    db,
    /** With it one service calls another. */
    token,
    stop: async () => {
      await stopAll();
      end();
    },
    /** Waits for the next mail to this address and returns the link in it. */
    async link(to: string, pattern: RegExp, after = 0): Promise<string> {
      for (const end = Date.now() + 15_000; Date.now() < end; await sleep(100)) {
        const found = mail.mails
          .slice(after)
          .find((m) => m.to.toLowerCase() === to.toLowerCase())
          ?.text.match(pattern)?.[0];
        if (found) return found.replaceAll("&amp;", "&");
      }
      throw new Error(`no mail to ${to} came`);
    },
  };
}
