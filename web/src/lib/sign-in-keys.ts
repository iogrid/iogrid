import { createPrivateKey, hkdfSync, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";

import { compactDecrypt, CompactEncrypt } from "jose";

import { queryClient } from "@/db/client";
import { googleSignInEnabled } from "@/lib/google-oauth";

/*
 * What this installation has from Google and from Apple for "Continue with ...". It comes later
 * or never (docs/RUNBOOKS.md §5, "Sign-in with Google and Apple"), and in one of two ways:
 *
 *  - as files of one folder, from two Secrets that the pod sees there. They are read at each use;
 *  - typed in at /account/sign-in-keys by the one person who may. Then it lies in the database of
 *    this website, sealed. That needs no right in the cluster for a process that the public
 *    reaches, and nobody else ever has it in his hands.
 *
 * The files win. A button is there while its part is complete. For the server only.
 */

export interface GoogleKeys {
  clientId: string;
  clientSecret: string;
}

export interface AppleKeys {
  /** The Services ID. */
  clientId: string;
  teamId: string;
  keyId: string;
  /** What Apple gives out once, as AuthKey_<key id>.p8. */
  key: KeyObject;
}

/** `at`: when it was typed in; not there when it comes from the files. */
export interface SignInKeys {
  google?: GoogleKeys & { at?: Date };
  apple?: AppleKeys & { at?: Date };
}

/** What is typed in. The names are all that can ever be written. */
export interface Typed {
  google: { clientId: string; clientSecret: string };
  apple: { clientId: string; teamId: string; keyId: string; pem: string };
}
type Row<T> = Partial<T> & { at?: Date };
type Rows = { [Name in keyof Typed]?: Row<Typed[Name]> };

function file(name: string): string {
  const dir = process.env.IOGRID_SIGN_IN_DIR || "/var/run/secrets/iogrid-sign-in";
  try {
    return readFileSync(path.join(dir, name), "utf8").trim();
  } catch {
    return "";
  }
}

/** The client of Google, or none while a part of it is missing or a placeholder. */
function google({ clientId, clientSecret, at }: Row<Typed["google"]> = {}): SignInKeys["google"] {
  if (!clientId || !clientSecret) return undefined;
  return googleSignInEnabled(clientId) && googleSignInEnabled(clientSecret) ? { clientId, clientSecret, at } : undefined;
}

/** The client of Apple, or none while a part of it is missing or the key is no such key. */
function apple({ clientId, teamId, keyId, pem, at }: Row<Typed["apple"]> = {}): SignInKeys["apple"] {
  if (!clientId || !teamId || !keyId || !pem) return undefined;
  const key = appleKey(pem);
  return key && { clientId, teamId, keyId, key, at };
}

/** The key in the file from Apple: a private one on the curve P-256. */
export function appleKey(pem: string): KeyObject | undefined {
  try {
    const key = createPrivateKey(pem);
    return key.asymmetricKeyDetails?.namedCurve === "prime256v1" ? key : undefined;
  } catch {
    return undefined;
  }
}

function together(typed: Rows): SignInKeys {
  return {
    google:
      google({ clientId: file("google-client-id"), clientSecret: file("google-client-secret") }) ??
      google({ clientId: process.env.GOOGLE_CLIENT_ID, clientSecret: process.env.GOOGLE_CLIENT_SECRET }) ??
      google(typed.google),
    apple:
      apple({
        clientId: file("apple-services-id"),
        teamId: file("apple-team-id"),
        keyId: file("apple-key-id"),
        pem: file("apple-key.p8"),
      }) ?? apple(typed.apple),
  };
}

/** For so long what was typed in is good without a look into the database. */
const FRESH_MS = 30_000;
/** Every page asks for the session, and so for this: a dead database may not hold them all up. */
const PATIENCE_MS = 2_000;

let typed: Rows = {};
let askedAt = -Infinity;
let asking: Promise<unknown> | undefined;

/** What there is, at most half a minute old. */
export async function signInKeys(): Promise<SignInKeys> {
  if (Date.now() - askedAt > FRESH_MS) {
    askedAt = Date.now();
    asking = Promise.race([
      readTyped().then(
        (rows) => (typed = rows),
        (err) => console.error(`nobody knows whether keys of Google or Apple were typed in: ${(err as Error).message}`),
      ),
      new Promise((on) => setTimeout(on, PATIENCE_MS)),
    ]);
  }
  await asking;
  return together(typed);
}

/** What there is at this moment, for the page where they are typed in. */
export async function signInKeysNow(): Promise<SignInKeys> {
  typed = await readTyped();
  return together(typed);
}

/** Stores what was typed in, in the place of what was typed in before. */
export async function storeKeys<Name extends keyof Typed>(name: Name, value: Typed[Name]): Promise<void> {
  const sql = database();
  if (!(await isThere())) {
    await sql`
      CREATE TABLE IF NOT EXISTS sign_in_key (
        name      TEXT PRIMARY KEY CHECK (name IN ('google', 'apple')),
        sealed    TEXT NOT NULL,
        stored_at TIMESTAMPTZ NOT NULL DEFAULT now()
      )`;
  }
  await sql`
    INSERT INTO sign_in_key (name, sealed) VALUES (${name}, ${await seal(name, value)})
    ON CONFLICT (name) DO UPDATE SET sealed = excluded.sealed, stored_at = now()`;
  typed = await readTyped();
}

function database() {
  if (!queryClient) throw new Error("this website has no database");
  return queryClient;
}

async function isThere(): Promise<boolean> {
  const [table] = await database()`SELECT to_regclass('sign_in_key') IS NOT NULL AS yes`;
  return table?.yes === true;
}

async function readTyped(): Promise<Rows> {
  if (!queryClient || !(await isThere())) return {};
  const rows: Rows = {};
  for (const { name, sealed, ms } of await queryClient`
    SELECT name, sealed, (extract(epoch FROM stored_at) * 1000)::float8 AS ms FROM sign_in_key`) {
    try {
      rows[name as keyof Typed] = { ...(await unseal(name, sealed)), at: new Date(ms) };
    } catch {
      console.error(`the keys of ${name} that were typed in cannot be read: AUTH_SECRET was another one then. They have to be typed in again.`);
    }
  }
  return rows;
}

/** Whoever has the database alone, or a copy of it, cannot read them: this key is in the secret of the sessions. */
function sealing(): Uint8Array {
  const secret = process.env.AUTH_SECRET || process.env.NEXTAUTH_SECRET;
  if (!secret) throw new Error("AUTH_SECRET is not set");
  return new Uint8Array(hkdfSync("sha256", secret, "", "iogrid sign-in keys", 32));
}

const seal = (name: string, value: object) =>
  new CompactEncrypt(new TextEncoder().encode(JSON.stringify(value)))
    .setProtectedHeader({ alg: "dir", enc: "A256GCM", kid: name })
    .encrypt(sealing());

async function unseal(name: string, sealed: string): Promise<object> {
  const { plaintext, protectedHeader } = await compactDecrypt(sealed, sealing(), {
    keyManagementAlgorithms: ["dir"],
    contentEncryptionAlgorithms: ["A256GCM"],
  });
  if (protectedHeader.kid !== name) throw new Error("the one stands in the place of the other");
  return JSON.parse(new TextDecoder().decode(plaintext)) as object;
}
