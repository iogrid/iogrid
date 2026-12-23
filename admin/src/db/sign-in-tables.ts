import type { Sql } from "postgres";

// The tables of a sign-in (schema.ts), created when the server starts
// (instrumentation.ts). web/ and admin/ have the same copy.
//
// Every statement may run again and again, on a database of any age: it only
// adds what is missing. So a start never changes or removes what a newer
// version has made, and tables that an operator created by hand stay as they
// are. A later change is one more statement of that kind, and one more thing
// that `complete` looks for.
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
`;

export async function createSignInTables(sql: Sql): Promise<void> {
  // Asked first, because a role that may only read and write the tables of an
  // installation is refused by CREATE TABLE even when the table exists.
  const [{ complete }] = await sql<[{ complete: boolean }]>`
    SELECT to_regclass('"user"') IS NOT NULL
       AND to_regclass('"account"') IS NOT NULL
       AND to_regclass('"session"') IS NOT NULL
       AND to_regclass('"verificationToken"') IS NOT NULL AS complete`;
  if (complete) return;
  await sql.begin(async (tx) => {
    // One start at a time: two at once would collide in the catalogue.
    await tx`SELECT pg_advisory_xact_lock(hashtext('iogrid sign-in tables'))`;
    await tx.unsafe(statements);
  });
}

const RETRY_MS = 10_000;
const START_WAITS_MS = 5_000;

// Resolves when the tables are there, or after a few seconds: most pages need
// no database, so an unreachable one must not keep the website down. The work
// goes on behind it until it has succeeded.
export async function prepareSignInTables(sql: Sql): Promise<void> {
  const attempt = async (): Promise<void> => {
    try {
      await createSignInTables(sql);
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
