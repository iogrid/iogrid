// Makes a ready sign-in link for an invited person: the same as the link in a mail,
// without the mail. For the operator, in the pod of the website and with its
// settings (scripts/sign-in-link.sh, docs/RUNBOOKS.md, "Closed website"):
//
//   node sign-in-link.cjs <address> <hours, at most 168> [<path of this website>]
//
// The link alone goes to the standard output. Whoever has it signs in as that
// person, once: it belongs into a file that nobody else can read.
"use strict";

const { createHash, randomBytes } = require("node:crypto");
const { readFileSync } = require("node:fs");

require("./settings-from-files.cjs");

const MOST_HOURS = 7 * 24;

async function main(env, [typed, hours, landing = "/customer", ...more]) {
  const good = Number(hours) * 3_600_000;
  if (!typed || more.length > 0 || !(good > 0 && Number(hours) <= MOST_HOURS)) {
    throw new Error(`usage: node sign-in-link.cjs <address> <hours, at most ${MOST_HOURS}> [<path of this website>]`);
  }
  // The first two as NextAuth finds them, or its link would be another one.
  const secret = env.AUTH_SECRET ?? env.NEXTAUTH_SECRET;
  const site = env.AUTH_URL ?? env.NEXTAUTH_URL;
  if (!secret || !site) throw new Error("AUTH_SECRET and AUTH_URL are not both set here");
  const { origin, pathname } = new URL(site);
  if (!landing.startsWith("/") || new URL(landing, origin).origin !== origin) {
    throw new Error("the path is not one of this website: it begins with one /");
  }

  // As src/lib/address.ts writes an address down.
  const email = typed.trim().normalize("NFKC").toLowerCase();
  if (!(await isInvited(env, email))) {
    throw new Error("this address is not invited: identity-svc invited add <address>");
  }
  const token = randomBytes(32).toString("hex");
  const expires = new Date(Date.now() + good).toISOString();
  const sql = await connect(env);
  try {
    // What NextAuth writes for the link in a mail, and looks for when it is used.
    await sql`
      INSERT INTO "verificationToken" ("identifier", "token", "expires")
      VALUES (${email}, ${createHash("sha256").update(token + secret).digest("hex")}, ${expires})`;
  } finally {
    await sql.end({ timeout: 5 });
  }
  const link = new URL(`${pathname === "/" ? "/api/auth" : pathname.replace(/\/$/, "")}/callback/nodemailer`, origin);
  link.search = String(new URLSearchParams({ callbackUrl: new URL(landing, origin).href, token, email }));
  return { link: link.href, expires };
}

// identity-svc has the list.
async function isInvited(env, email) {
  const url = env.IOGRID_IDENTITY_SVC_URL || "http://identity-svc.iogrid.svc.cluster.local:8080";
  let workload = {};
  try {
    const dir = env.IOGRID_WORKLOAD_DIR || "/var/run/secrets/iogrid-workload";
    workload = { "x-iogrid-workload": readFileSync(`${dir}/identity-svc`, "utf8").trim() };
  } catch {
    // It is counted there, and nobody is refused without it (src/lib/workload.ts).
  }
  const { status } = await fetch(`${url.replace(/\/+$/, "")}/internal/v1/invited`, {
    method: "POST",
    headers: { authorization: `Bearer ${env.IOGRID_SERVICE_TOKEN ?? ""}`, "content-type": "application/json", ...workload },
    body: JSON.stringify({ email }),
    redirect: "error",
    signal: AbortSignal.timeout(10_000),
  });
  if (status !== 204 && status !== 403) throw new Error(`identity-svc does not say who is invited: the answer is ${status}`);
  return status === 204;
}

// The database of the website, as src/db/client.ts and src/db/tls.ts reach it.
async function connect(env) {
  // Next.js has put only this form of the package into the image.
  const { default: postgres } = await import("postgres");
  const dir = env.DATABASE_BINDING_DIR;
  const part = (name) => readFileSync(`${dir}/${name}`, "utf8").replace(/\n$/, "");
  let address;
  let sslmode;
  let root;
  if (dir) {
    address = { host: part("host"), port: Number(part("port")), database: part("database"), username: part("username"), password: part("password") };
    sslmode = part("sslmode");
    root = `${dir}/ca.crt`;
  } else {
    if (!URL.canParse(env.DATABASE_URL ?? "")) throw new Error("DATABASE_URL is not a valid address");
    const url = new URL(env.DATABASE_URL);
    sslmode = url.searchParams.get("sslmode") || env.PGSSLMODE || "prefer";
    root = url.searchParams.get("sslrootcert") || env.PGSSLROOTCERT;
    url.searchParams.delete("sslmode");
    url.searchParams.delete("sslrootcert");
    address = url.href;
  }
  const ca = () => (root && root !== "system" ? readFileSync(root, "utf8") : undefined);
  const ssl = {
    disable: () => false,
    allow: () => "prefer",
    prefer: () => "prefer",
    require: () => "require",
    "verify-ca": () => ({ ca: ca(), checkServerIdentity: () => undefined }),
    "verify-full": () => ({ ca: ca() }),
  }[sslmode];
  if (!ssl) throw new Error("sslmode must be disable, allow, prefer, require, verify-ca or verify-full");
  const options = { ssl: ssl(), max: 1, connect_timeout: 10 };
  // The driver reads the second argument only behind an address that is a text.
  return typeof address === "string" ? postgres(address, options) : postgres({ ...address, ...options });
}

main(process.env, process.argv.slice(2)).then(
  ({ link, expires }) => {
    console.log(link);
    console.error(`good once, until ${expires}`);
  },
  (err) => {
    // Of an error of the database only its code: its text can have a setting in it.
    console.error(`no link: ${err.code ?? err.message}`);
    process.exitCode = 1;
  },
);
