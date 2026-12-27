// @vitest-environment node
import postgres, { type Sql } from "postgres";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { createSignInTables } from "@/db/sign-in-tables";
import { forgetGone } from "@/lib/forget-gone";

vi.mock("@/lib/workload", () => ({ workloadHeader: async () => ({ "x-iogrid-workload": "me" }) }));

const server = process.env.DATABASE_URL;

/** With a real PostgreSQL only: `with-postgres … vitest run`. */
describe.skipIf(!server)("the website's own row of somebody who has deleted the account", () => {
  let sql: Sql;
  const known = new Set<string>();
  const asked = vi.fn(async (_url: string, init: RequestInit) => {
    const { mails } = JSON.parse(String(init.body)) as { mails: string[] };
    return Response.json({ unknown: [...mails.filter((m) => !known.has(m)), "somebody@else.example"] });
  });

  beforeAll(async () => {
    sql = postgres(server!, { max: 1, onnotice: () => {} });
    await createSignInTables(sql);
  });
  afterAll(() => sql?.end());
  beforeEach(async () => {
    vi.stubGlobal("fetch", asked);
    vi.stubEnv("IOGRID_IDENTITY_SVC_URL", "http://identity/");
    vi.stubEnv("IOGRID_SERVICE_TOKEN", "service");
    asked.mockClear();
    known.clear();
    await sql`DELETE FROM "user"`;
    await sql`DELETE FROM "verificationToken"`;
    for (const name of ["ann", "zoe"]) {
      const email = `${name}@example.org`;
      await sql`INSERT INTO "user" ("id", "name", "email", "image") VALUES (${name}, ${name}, ${email}, 'a picture')`;
      await sql`INSERT INTO "account" ("userId", "type", "provider", "providerAccountId") VALUES (${name}, 'oidc', 'google', ${name})`;
      await sql`INSERT INTO "session" ("sessionToken", "userId", "expires") VALUES (${name}, ${name}, now())`;
      await sql`INSERT INTO "verificationToken" ("identifier", "token", "expires") VALUES (${email}, 'x', now())`;
    }
    known.add("ann@example.org");
  });

  /** In every table of the database, also one that is added later. */
  const tablesWith = async (word: string) => {
    const tables = await sql<{ name: string }[]>`
      SELECT table_name AS name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`;
    const found: string[] = [];
    for (const { name } of tables) {
      const [{ n }] = await sql.unsafe<{ n: number }[]>(`SELECT count(*)::int AS n FROM "${name}" x WHERE x::text LIKE '%${word}%'`);
      if (n > 0) found.push(name);
    }
    return found;
  };

  it("has no table that nobody has thought about", async () => {
    const tables = await sql<{ name: string }[]>`
      SELECT table_name AS name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`;
    // Whoever adds one puts the person into it in beforeEach, and sees here that it goes with them.
    expect(tables.map((t) => t.name)).toEqual(["account", "session", "user", "verificationToken"]);
  });

  it("goes at the second look, with all that hangs on it, and nobody else's does", async () => {
    const all = ["account", "session", "user", "verificationToken"];
    const first = await forgetGone(sql, new Set());
    expect([...first]).toEqual(["zoe@example.org"]);
    expect(await tablesWith("zoe")).toEqual(all);
    expect(await forgetGone(sql, first)).toEqual(new Set());
    expect(await tablesWith("zoe")).toEqual([]);
    expect(await tablesWith("ann")).toEqual(all);
    const [url, init] = asked.mock.calls[0]!;
    expect(url).toBe("http://identity/internal/v1/people/unknown");
    expect(init).toMatchObject({ method: "POST", redirect: "error" });
    expect(init.headers).toMatchObject({ authorization: "Bearer service", "x-iogrid-workload": "me" });
  });

  it("stays when the person is known again at the second look", async () => {
    const first = await forgetGone(sql, new Set());
    known.add("zoe@example.org");
    await forgetGone(sql, first);
    expect(await tablesWith("zoe")).toHaveLength(4);
  });

  it("stays when identity-svc does not answer", async () => {
    vi.stubGlobal("fetch", async () => new Response(null, { status: 503 }));
    await expect(forgetGone(sql, new Set(["zoe@example.org"]))).rejects.toThrow("503");
    expect(await tablesWith("zoe")).toHaveLength(4);
  });

  it("asks about everybody, 500 at a time", async () => {
    await sql`INSERT INTO "user" ("id", "email") SELECT n::text, 'p' || n || '@example.org' FROM generate_series(1, 1100) n`;
    const first = await forgetGone(sql, new Set());
    expect(first.size).toBe(1101);
    expect(asked).toHaveBeenCalledTimes(3);
  });
});
