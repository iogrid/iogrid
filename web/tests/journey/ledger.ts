import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import path from "node:path";

import postgres from "postgres";

import { freePort } from "../../../scripts/free-port.mjs";
import { Service } from "./services";

const WORKSPACE = "66666666-6666-4666-8666-666666666666";

/**
 * billing-svc on an empty database of its own, for a stage with build-gateway: without the
 * ledger no build is accepted, and without credit neither (docs/adr/0004). `env` is what
 * build-gateway has to know of it; the workspace of its key gets credit at the start.
 */
export async function ledger(tmp: string, database: string, token: string) {
  const file = path.join(tmp, "billing-svc");
  execFileSync("go", ["build", "-o", file, "./cmd/billing-svc"], {
    cwd: path.resolve(__dirname, "../../../coordinator/services/billing-svc"),
    env: { ...process.env, GOWORK: "off", CGO_ENABLED: "0" },
    stdio: "inherit",
  });

  const db = new URL(process.env.DATABASE_URL ?? "postgres://postgres:postgres@localhost:5432/postgres");
  const sql = postgres(db.href, { max: 1, onnotice: () => {} });
  await sql.unsafe(`DROP DATABASE IF EXISTS ${database} WITH (FORCE)`);
  await sql.unsafe(`CREATE DATABASE ${database}`);
  await sql.end();
  db.pathname = `/${database}`;

  const port = await freePort();
  const service = new Service("billing-svc", port, { file, args: [], cwd: tmp }, {
    LISTEN_ADDR: `127.0.0.1:${port}`,
    DATABASE_URL: db.href,
    IOGRID_SERVICE_TOKEN: token,
    // The tests order in minutes what a customer orders in a day, and leave much of it open.
    IOGRID_CREDIT_BUILDS_PER_HOUR: "1000",
    IOGRID_CREDIT_OPEN_BUILDS: "1000",
    IOGRID_CREDIT_WORKSPACE_OPEN_BUILDS: "1000",
  }, "/readyz");
  return {
    service,
    env: { BILLING_SVC_URL: service.url, IOGRID_SERVICE_TOKEN: token, BUILD_GATEWAY_STATIC_WORKSPACE: WORKSPACE },
    async start() {
      await service.start();
      const r = await fetch(`${service.url}/v1/credit/grants`, {
        method: "POST",
        headers: { Authorization: `Bearer ${token}` },
        body: JSON.stringify({ id: randomUUID(), workspace_id: WORKSPACE, amount: "1000000000000", by: "a test", reason: "to build with" }),
      });
      if (!r.ok) throw new Error(`the credit: ${r.status} ${await r.text()}`);
    },
  };
}
