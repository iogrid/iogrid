// Lets web and admin take their secrets from mounted files instead of
// environment variables: X_FILE for every setting X in `names`, or all of them in
// SETTINGS_FILES, and DATABASE_BINDING_DIR (docs/RUNBOOKS.md §5, "Secrets as files"). And refuses
// half a sign-in at the organization's own issuer (IOGRID_OIDC_…, same place).
//
// The image starts the server with `node -r ./settings-from-files.cjs`, so this
// runs before the first module of the app, also before those that read
// process.env while they are loaded.
//
// web/ and admin/ have the same copy, because each image is built from its own
// folder; a test compares the two.
"use strict";

const { readFileSync } = require("node:fs");
const { join } = require("node:path");

const names = [
  "AUTH_SECRET",
  "DATABASE_URL",
  "EMAIL_SERVER_HOST",
  "EMAIL_SERVER_PASSWORD",
  "EMAIL_SERVER_PORT",
  "EMAIL_SERVER_USER",
  "GOOGLE_CLIENT_ID",
  "GOOGLE_CLIENT_SECRET",
  "IOGRID_OIDC_CLIENT_SECRET",
  "IOGRID_SERVICE_TOKEN",
  "NEXTAUTH_SECRET",
];

// The content of a file without its last newline. A message names the setting,
// never the path: whoever swaps X and X_FILE has the secret there.
function read(setting, path) {
  let value;
  try {
    value = readFileSync(path, "utf8").replace(/\n$/, "");
  } catch (err) {
    throw new Error(`${setting}: the file cannot be read: ${err.code}`);
  }
  if (value === "") throw new Error(`${setting}: the file is empty`);
  return value;
}

function bothSet(a, b) {
  return new Error(`${a} and ${b} are both set: remove one of them`);
}

function load(env) {
  // SETTINGS_FILES, many X_FILE in one variable: X=<path> Y=<path>. For clusters
  // whose policy refuses a variable that is named like a secret.
  (env.SETTINGS_FILES || "").split(/\s+/).filter(Boolean).forEach((entry, i) => {
    const [, name, path] = /^([^=]+)=(.+)$/.exec(entry) || [];
    if (!names.includes(name)) {
      throw new Error(`SETTINGS_FILES: entry ${i + 1} is not <setting>=<path> with a setting that can come from a file`);
    }
    if (env[`${name}_FILE`]) throw new Error(`${name}_FILE is set twice: once in SETTINGS_FILES`);
    env[`${name}_FILE`] = path;
  });
  delete env.SETTINGS_FILES;
  const dir = env.DATABASE_BINDING_DIR;
  if (dir) {
    for (const other of ["DATABASE_URL", "DATABASE_URL_FILE"]) {
      if (env[other]) throw bothSet(other, "DATABASE_BINDING_DIR");
    }
    // Only checked here. src/db/client.ts reads them, for every new connection.
    const part = (name) => read(`DATABASE_BINDING_DIR, file ${name}`, join(dir, name));
    ["host", "port", "database", "username", "password"].forEach(part);
    if (part("sslmode").startsWith("verify-")) part("ca.crt");
  }
  for (const name of names) {
    const path = env[`${name}_FILE`];
    if (!path) continue;
    if (env[name]) throw bothSet(name, `${name}_FILE`);
    const value = read(`${name}_FILE`, path);
    if (value.includes("\0")) throw new Error(`${name}_FILE: the value cannot be used`);
    env[name] = value;
    // A worker thread runs this file again, in the environment made here.
    delete env[`${name}_FILE`];
  }
}

// src/lib/organization.ts uses these settings. No value is in a message.
function checkIssuer(env) {
  const needed = ["IOGRID_OIDC_ISSUER", "IOGRID_OIDC_CLIENT_ID", "IOGRID_OIDC_CLIENT_SECRET"];
  const given = [...needed, "IOGRID_OIDC_NAME"].filter((name) => env[name]);
  const missing = needed.filter((name) => !env[name]);
  if (given.length === 0) return;
  if (missing.length > 0) {
    throw new Error(`${given.join(", ")} set without ${missing.join(", ")}: set all of them or none`);
  }
  // Whoever answers under this address says who somebody is: it needs TLS.
  if (!/^https:\/\/[^\s?#@]+$/.test(env.IOGRID_OIDC_ISSUER) || !URL.canParse(env.IOGRID_OIDC_ISSUER)) {
    throw new Error("IOGRID_OIDC_ISSUER is not an https address without a query, a fragment and a login");
  }
}

try {
  load(process.env);
  checkIssuer(process.env);
} catch (err) {
  console.error(`refusing to start: ${err.message}`);
  process.exit(1);
}

module.exports = { names };
