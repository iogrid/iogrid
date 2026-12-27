import type { Sql } from "postgres";

import { identityUrl } from "@/lib/sign-in-mail";
import { workloadHeader } from "@/lib/workload";

/**
 * The website keeps a row of its own for whoever has signed in here: address, name, picture. An
 * account that is deleted goes in the services first, and here within two hours: this asks
 * identity-svc which of the addresses were given up there. One that identity-svc has never heard of
 * is none of them: that person has not signed in since the website asks there, and the id of the row
 * here is the one that their computers are registered under.
 *
 * An address has to be unknown twice, an hour apart: at a first sign-in the row here is made a
 * moment before identity-svc hears of the person.
 */

const EVERY_MS = 60 * 60_000;
/** The most that identity-svc takes in one question. */
const AT_ONCE = 500;

/** Which of these addresses were given up, and nobody has them now. */
async function unknown(mails: string[]): Promise<string[]> {
  const res = await fetch(`${identityUrl()}/internal/v1/people/unknown`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
    },
    body: JSON.stringify({ mails }),
    redirect: "error", // it would take both tokens to another host
    signal: AbortSignal.timeout(10_000),
  });
  if (!res.ok) throw new Error(`identity-svc answers ${res.status}`);
  const gone = new Set(((await res.json()) as { unknown?: string[] }).unknown);
  return mails.filter((m) => gone.has(m)); // never more than was asked about
}

/** One look at all rows. Returns the addresses that are unknown for the first time, for the next look. */
export async function forgetGone(sql: Sql, before: ReadonlySet<string>): Promise<Set<string>> {
  const first = new Set<string>();
  for (let after = ""; ; ) {
    const rows = await sql<{ email: string }[]>`SELECT "email" FROM "user" WHERE "email" > ${after} ORDER BY "email" LIMIT ${AT_ONCE}`;
    if (rows.length === 0) return first;
    after = rows[rows.length - 1].email;
    for (const email of await unknown(rows.map((r) => r.email))) {
      if (!before.has(email)) {
        first.add(email);
        continue;
      }
      // What hangs on the row (account, session) goes with it.
      await sql`DELETE FROM "user" WHERE "email" = ${email}`;
      await sql`DELETE FROM "verificationToken" WHERE "identifier" = ${email}`;
    }
  }
}

/** Looks every hour, for as long as the server runs. A look that fails is made again at the next one. */
export function forgetEveryHour(newClient: () => Sql): void {
  let before: ReadonlySet<string> = new Set();
  const look = async () => {
    const sql = newClient();
    try {
      before = await forgetGone(sql, before);
    } catch (err) {
      console.error(`who has deleted the account is not looked up here, again in an hour: ${(err as Error).message}`);
    } finally {
      void sql.end({ timeout: 5 });
    }
  };
  setInterval(() => void look(), EVERY_MS).unref();
}
