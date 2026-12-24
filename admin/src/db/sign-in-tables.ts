import { getTableConfig } from "drizzle-orm/pg-core";
import type { Sql } from "postgres";

import * as schema from "./schema";

// The tables of a sign-in (schema.ts), created when the server starts
// (instrumentation.ts). web/ and admin/ have the same copy.
//
// Every statement may run again and again, on a database of any age: it only
// adds what is missing. So a start never changes or removes what a newer
// version has made, and complete tables that an operator created by hand stay
// as they are. A later change is one more statement of that kind.
const statements = `
CREATE TABLE IF NOT EXISTS "user" (
  "id" TEXT PRIMARY KEY NOT NULL,
  "name" TEXT,
  "email" TEXT UNIQUE,
  "emailVerified" TIMESTAMP,
  "image" TEXT
);

CREATE TABLE IF NOT EXISTS "account" (
  "userId" TEXT NOT NULL REFERENCES "user"("id") ON DELETE CASCADE,
  "type" TEXT NOT NULL,
  "provider" TEXT NOT NULL,
  "providerAccountId" TEXT NOT NULL,
  "refresh_token" TEXT,
  "access_token" TEXT,
  "expires_at" INTEGER,
  "token_type" TEXT,
  "scope" TEXT,
  "id_token" TEXT,
  "session_state" TEXT,
  PRIMARY KEY ("provider", "providerAccountId")
);

CREATE TABLE IF NOT EXISTS "session" (
  "sessionToken" TEXT PRIMARY KEY NOT NULL,
  "userId" TEXT NOT NULL REFERENCES "user"("id") ON DELETE CASCADE,
  "expires" TIMESTAMP NOT NULL
);

CREATE TABLE IF NOT EXISTS "verificationToken" (
  "identifier" TEXT NOT NULL,
  "token" TEXT NOT NULL,
  "expires" TIMESTAMP NOT NULL,
  PRIMARY KEY ("identifier", "token")
);

ALTER TABLE "user"
  ADD COLUMN IF NOT EXISTS "name" TEXT,
  ADD COLUMN IF NOT EXISTS "email" TEXT,
  ADD COLUMN IF NOT EXISTS "emailVerified" TIMESTAMP,
  ADD COLUMN IF NOT EXISTS "image" TEXT;

ALTER TABLE "account"
  ADD COLUMN IF NOT EXISTS "refresh_token" TEXT,
  ADD COLUMN IF NOT EXISTS "access_token" TEXT,
  ADD COLUMN IF NOT EXISTS "expires_at" INTEGER,
  ADD COLUMN IF NOT EXISTS "token_type" TEXT,
  ADD COLUMN IF NOT EXISTS "scope" TEXT,
  ADD COLUMN IF NOT EXISTS "id_token" TEXT,
  ADD COLUMN IF NOT EXISTS "session_state" TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS "user_email_key" ON "user" ("email");
`;

// A sign-in reads and writes every column of schema.ts, and a new person is
// added with ON CONFLICT ("email"), which needs the index.
const UNIQUE_EMAIL = "a unique index on user.email";
const needed = [
  ...Object.values(schema)
    .map(getTableConfig)
    .flatMap((t) => t.columns.map((c) => `${t.name}.${c.name}`)),
  UNIQUE_EMAIL,
];

// The rights are those that a sign-in uses (lib/find-by-address.ts), and only
// asked for a table that is there. A standby takes no changes either.
async function missing(sql: Sql): Promise<string[]> {
  const rows = await sql<{ what: string; lacks: boolean }[]>`
    SELECT t.name || '.' || a.attname AS what, false AS lacks
      FROM (VALUES ('user'), ('account'), ('session'), ('verificationToken')) AS t (name)
      JOIN pg_attribute a ON a.attrelid = to_regclass(quote_ident(t.name))
     WHERE a.attnum > 0 AND NOT a.attisdropped
    UNION ALL
    SELECT ${UNIQUE_EMAIL}::text, false
      FROM pg_index i
      JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
     WHERE i.indrelid = to_regclass('"user"') AND a.attname = 'email'
       AND i.indisunique AND i.indisvalid AND i.indimmediate
       AND i.indnkeyatts = 1 AND i.indpred IS NULL
    UNION ALL
    SELECT 'the right to ' || r.may || ' in ' || r.name, true
      FROM (VALUES ('user', 'SELECT'), ('user', 'INSERT'), ('user', 'UPDATE'),
                   ('verificationToken', 'SELECT'), ('verificationToken', 'INSERT'),
                   ('verificationToken', 'DELETE')) AS r (name, may)
     WHERE NOT has_table_privilege(to_regclass(quote_ident(r.name)), r.may)
    UNION ALL
    SELECT 'the right to change anything', true
     WHERE current_setting('transaction_read_only') = 'on'`;
  const there = new Set(rows.filter((r) => !r.lacks).map((r) => r.what));
  return [
    ...needed.filter((what) => !there.has(what)),
    ...rows.filter((r) => r.lacks).map((r) => r.what),
  ];
}

export async function createSignInTables(sql: Sql): Promise<void> {
  // Asked first, because a role that may only read and write the tables of an
  // installation is refused by CREATE TABLE even when the table exists.
  const lacks = await missing(sql);
  if (lacks.length === 0) return;
  try {
    await sql.begin(async (tx) => {
      // The server ends a wait for a lock itself: it would not notice that this
      // side has given up, and every try would leave a session waiting there.
      await tx`SET LOCAL lock_timeout = '10s'`;
      // One start at a time: two at once would collide in the catalogue.
      await tx`SELECT pg_advisory_xact_lock(hashtext('iogrid sign-in tables'))`;
      // No line in the log for each thing that is there already.
      await tx`SET LOCAL client_min_messages = warning`;
      await tx.unsafe(statements);
    });
    if ((await missing(sql)).length > 0) {
      throw new Error("the tables that are there are of another kind");
    }
  } catch (err) {
    throw new Error(
      `the database lacks ${lacks.join(", ")}, which cannot be added: ${(err as Error).message}`,
    );
  }
}

// Does the work on a connection of its own, which ends with it. One that dies
// without a word, for example with the machine behind it, gives no error for many
// minutes. So nobody waits longer than `seconds`, and the next try has a new one.
async function alone<T>(
  newClient: () => Sql,
  seconds: number,
  work: (sql: Sql) => Promise<T>,
): Promise<T> {
  const sql = newClient();
  let timer: NodeJS.Timeout | undefined;
  try {
    return await Promise.race([
      work(sql),
      new Promise<never>((_, no) => {
        timer = setTimeout(
          () => no(new Error(`no answer for ${seconds} seconds`)),
          seconds * 1_000,
        );
      }),
    ]);
  } finally {
    clearTimeout(timer);
    void sql.end({ timeout: 0 });
  }
}

const ANSWER_MS = 2_000;
const QUESTION_S = 5;
let found = false;
let asking: Promise<void> | undefined;

// Whether the tables have been there once since the server started, for /readyz.
// Asked until they are and never again. No answer within 2 seconds, less than the
// probe waits, is a no. The question goes on for some seconds more, so that a slow
// database can still say yes at the next call.
export async function signInTablesFound(newClient: () => Sql): Promise<boolean> {
  if (found) return true;
  asking ??= alone(newClient, QUESTION_S, missing)
    .then(
      (lacks) => {
        found = lacks.length === 0;
      },
      () => {}, // prepareSignInTables has the reason in the log
    )
    .finally(() => {
      asking = undefined;
    });
  await Promise.race([
    asking,
    new Promise((on) => setTimeout(on, ANSWER_MS)),
  ]);
  return found;
}

const MAKING_S = 20;
const RETRY_MS = 10_000;
const START_WAITS_MS = 5_000;

// Resolves when the tables are there, or after a few seconds: most pages need
// no database, so an unreachable one must not keep the website down. The work
// goes on behind it until it has succeeded.
export async function prepareSignInTables(
  newClient: () => Sql,
): Promise<void> {
  const attempt = async (): Promise<void> => {
    try {
      await alone(newClient, MAKING_S, createSignInTables);
    } catch (err) {
      console.error(
        `nobody can sign in, the tables are not ready: ${(err as Error).message}`,
      );
      await new Promise((again) => setTimeout(again, RETRY_MS));
      return attempt();
    }
  };
  await Promise.race([
    attempt(),
    new Promise((on) => setTimeout(on, START_WAITS_MS)),
  ]);
}
