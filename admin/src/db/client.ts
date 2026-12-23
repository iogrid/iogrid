import { readFileSync } from "node:fs";
import { drizzle } from "drizzle-orm/postgres-js";
import postgres from "postgres";
import * as schema from "./schema";

// Drizzle client used by @auth/drizzle-adapter. Reads DATABASE_URL or
// DATABASE_BINDING_DIR at request time (NOT build time — Next.js production
// builds run without the env, which is fine since this module is only imported
// from the Node-only auth surface).

const connectionString = process.env.DATABASE_URL;
const bindingDir = process.env.DATABASE_BINDING_DIR;

function fromAddress(address: string) {
  // A "/", "?" or "#" in the password that is not percent-encoded ends the host
  // part before the "@". The rest of the password is then read as the host or the
  // name of the database, and errors have both in them. The library does the same
  // with a "," between two "@", which it takes for a list of hosts.
  if (/:\/\/([^/?#]*[/?#][^]*@|[^@/?#]*@(?=[^/?#]*@)[^/?#]*,)/.test(address)) {
    throw new Error("DATABASE_URL is not a valid address");
  }
  try {
    return postgres(address, {
      ssl: process.env.PGSSLMODE === "disable" ? false : "prefer",
      max: 5,
    });
  } catch {
    // The original error has the whole address in it, with the password.
    throw new Error("DATABASE_URL is not a valid address");
  }
}

// The files of the platform's postgres contract v1. settings-from-files.cjs has
// checked at the start that they are there.
function fromBinding(dir: string) {
  const part = (name: string) =>
    readFileSync(`${dir}/${name}`, "utf8").replace(/\n$/, "");
  const sslmode = part("sslmode");
  return postgres({
    host: part("host"),
    port: Number(part("port")),
    database: part("database"),
    username: part("username"),
    // Asked for every new connection, so a new password needs no restart.
    password: () => part("password"),
    ssl:
      sslmode === "verify-full"
        ? { ca: part("ca.crt") }
        : sslmode === "verify-ca"
          ? { ca: part("ca.crt"), checkServerIdentity: () => undefined }
          : sslmode === "disable"
            ? false
            : "require",
    max: 5,
  });
}

const queryClient = bindingDir
  ? fromBinding(bindingDir)
  : connectionString
    ? fromAddress(connectionString)
    : null;

export const db = queryClient
  ? drizzle(queryClient, { schema })
  : (null as unknown as ReturnType<typeof drizzle>);
