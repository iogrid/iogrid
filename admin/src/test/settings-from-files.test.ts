// @vitest-environment node
import { spawnSync } from "node:child_process";
import {
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { inspect } from "node:util";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";

// web/ and admin/ have the same copy of this test, too.
const app = process.cwd();
const preload = path.join(app, "settings-from-files.cjs");
const { names } = createRequire(import.meta.url)(preload) as {
  names: string[];
};

const nasty = `p@ss:w/o?r#d%41 &=+,;'"\\$[é]`;
const dir = mkdtempSync(path.join(tmpdir(), "settings-"));
afterAll(() => rmSync(dir, { recursive: true }));

let n = 0;
function file(content: string) {
  const p = path.join(dir, `f=${n++}`);
  writeFileSync(p, content);
  return p;
}

// Starts node as the image does. The script reads its environment while it is
// loaded, like the modules of the app.
function start(env: Record<string, string>, script = "process.env") {
  const r = spawnSync(
    process.execPath,
    ["-r", preload, "-e", `console.log(JSON.stringify(${script}))`],
    { env: { NODE_ENV: "test", ...env }, encoding: "utf8" },
  );
  return {
    code: r.status,
    env: r.status === 0 ? JSON.parse(r.stdout) : {},
    err: r.stderr,
  };
}

function refused(env: Record<string, string>, ...words: string[]) {
  const r = start(env);
  expect(r.code).toBe(1);
  for (const w of words) expect(r.err).toContain(w);
  expect(r.err).not.toContain("s3cr3t");
  expect(r.err).not.toContain(nasty);
}

describe("the list of files in one variable", () => {
  it("gives every setting in it, beside those that have a variable of their own", () => {
    const { env } = start({
      SETTINGS_FILES: `AUTH_SECRET=${file("a=b\n")}\n  IOGRID_SERVICE_TOKEN=${file("two")} `,
      EMAIL_SERVER_HOST_FILE: file("three"),
    });
    expect(env).toMatchObject({
      AUTH_SECRET: "a=b",
      IOGRID_SERVICE_TOKEN: "two",
      EMAIL_SERVER_HOST: "three",
    });
    // A worker thread runs the file again, in this environment.
    expect(Object.keys(env).filter((name) => /FILES?$/.test(name))).toEqual([]);
  });

  it("is refused when an entry cannot be used, without its text", () => {
    const good = `AUTH_SECRET=${file("x")}`;
    for (const bad of ["s3cr3t", "AUTH_SECRET=", "=/x", "LOG_LEVEL=/x", "AUTH_SECRET_FILE=/x"]) {
      refused({ SETTINGS_FILES: `${good} ${bad}` }, "SETTINGS_FILES: entry 2");
    }
    refused({ SETTINGS_FILES: `${good} ${good}` }, "AUTH_SECRET_FILE is set twice");
    refused({ SETTINGS_FILES: good, AUTH_SECRET: "s3cr3t" }, "AUTH_SECRET and AUTH_SECRET_FILE");
    refused({ SETTINGS_FILES: "AUTH_SECRET=/s3cr3t" }, "AUTH_SECRET_FILE: the file cannot be read");
  });
});

const issuer: Record<string, string> = {
  IOGRID_OIDC_ISSUER: "https://sign-in.example.org/realms/grid",
  IOGRID_OIDC_CLIENT_ID: "grid",
  IOGRID_OIDC_CLIENT_SECRET: "s3cr3t",
};

describe("the organization's issuer", () => {
  const without = (name: string) => {
    const { [name]: _, ...rest } = issuer;
    return rest;
  };

  it("is there with all its settings, with or without a text for the button", () => {
    expect(start(issuer).code).toBe(0);
    expect(start({ ...issuer, IOGRID_OIDC_NAME: "Sign in" }).code).toBe(0);
    const { env } = start({
      ...without("IOGRID_OIDC_CLIENT_SECRET"),
      IOGRID_OIDC_CLIENT_SECRET_FILE: file("from-a-file\n"),
    });
    expect(env.IOGRID_OIDC_CLIENT_SECRET).toBe("from-a-file");
  });

  it("is not there without any of them, also when they are empty", () => {
    expect(start({}).code).toBe(0);
    const empty = Object.keys(issuer).map((name) => [name, ""]);
    expect(start({ ...Object.fromEntries(empty), IOGRID_OIDC_NAME: "" }).code).toBe(0);
  });

  it.each(Object.keys(issuer))("is refused without %s", (name) => {
    refused(without(name), `without ${name}: set all of them or none`);
    refused({ ...issuer, [name]: "" }, `without ${name}:`);
    refused(
      { [name]: issuer[name]! },
      `${name} set without ${Object.keys(without(name)).join(", ")}:`,
    );
  });

  it("is refused with nothing but a text for the button", () => {
    refused({ IOGRID_OIDC_NAME: "Sign in" }, "IOGRID_OIDC_NAME set without IOGRID_OIDC_ISSUER");
  });

  it.each([
    "http://sign-in.example.org/realms/grid",
    "sign-in.example.org/realms/grid",
    "https://",
    "https://user:s3cr3t@sign-in.example.org/",
    "https://sign-in.example.org/?realm=s3cr3t",
    "https://sign-in.example.org/#s3cr3t",
    " https://sign-in.example.org/",
  ])("is refused with the address %s", (address) => {
    refused({ ...issuer, IOGRID_OIDC_ISSUER: address }, "IOGRID_OIDC_ISSUER is not an https address");
  });
});

describe("X_FILE", () => {
  it.each(names)("%s", (name) => {
    const { [name]: _, ...rest } = name.startsWith("IOGRID_OIDC_") ? issuer : {};
    expect(start({ ...rest, [`${name}_FILE`]: file(`${nasty}\n`) }).env[name]).toBe(nasty);
    expect(start({ ...rest, [name]: "plain" }).env[name]).toBe("plain");
    refused(
      { [name]: "s3cr3t", [`${name}_FILE`]: file(nasty) },
      `${name} and ${name}_FILE`,
    );
  });

  it("removes one newline and nothing else", () => {
    for (const [content, want] of [
      ["v\n\n", "v\n"],
      ["v\r\n", "v\r"],
      [" v ", " v "],
    ]) {
      const { env } = start({ AUTH_SECRET_FILE: file(content!) });
      expect(env.AUTH_SECRET).toBe(want);
    }
  });

  it("stops for a file that cannot be used", () => {
    for (const p of [
      path.join(dir, "missing"),
      dir,
      file(""),
      file("\n"),
      file("s3cr3t\0"),
      "/s3cr3t/instead/of/a/path",
    ]) {
      refused({ AUTH_SECRET_FILE: p }, "AUTH_SECRET_FILE");
    }
  });

  it("works in a worker thread of the server as well", () => {
    const script = `new (require("node:worker_threads").Worker)(
      "console.log(JSON.stringify(process.env))", { eval: true }) && {}`;
    const r = spawnSync(process.execPath, ["-r", preload, "-e", script], {
      env: { NODE_ENV: "test", AUTH_SECRET_FILE: file("from-a-file") },
      encoding: "utf8",
    });
    expect(r.stderr).toBe("");
    expect(JSON.parse(r.stdout).AUTH_SECRET).toBe("from-a-file");
  });
});

describe("DATABASE_BINDING_DIR", () => {
  const parts = {
    host: "db",
    port: "5432",
    database: "web",
    username: "web",
    password: nasty,
    sslmode: "verify-full",
    "ca.crt": "PEM",
  };
  function binding(change: Record<string, string | null> = {}) {
    const d = mkdtempSync(path.join(dir, "binding-"));
    for (const [name, v] of Object.entries({ ...parts, ...change })) {
      if (v !== null) writeFileSync(path.join(d, name), `${v}\n`);
    }
    return d;
  }

  it("is accepted when it is complete", () => {
    expect(start({ DATABASE_BINDING_DIR: binding() }).code).toBe(0);
    const noCA = binding({ sslmode: "require", "ca.crt": null });
    expect(start({ DATABASE_BINDING_DIR: noCA }).code).toBe(0);
  });

  it.each(Object.keys(parts))("is refused without %s", (name) => {
    refused(
      { DATABASE_BINDING_DIR: binding({ [name]: null }) },
      "DATABASE_BINDING_DIR",
      name,
    );
  });

  it("is refused beside an address", () => {
    for (const other of ["DATABASE_URL", "DATABASE_URL_FILE"]) {
      refused(
        { DATABASE_BINDING_DIR: binding(), [other]: "postgres://u:s3cr3t@h/d" },
        other,
        "DATABASE_BINDING_DIR",
      );
    }
  });
});

// Most of these are valid URLs, in which a part of the password is the host or
// the name of the database.
describe("DATABASE_URL", () => {
  afterEach(() => vi.unstubAllEnvs());
  function load(password: string) {
    vi.resetModules();
    vi.stubEnv("DATABASE_URL", `postgres://user:${password}@localhost:1/db`);
    return import("../db/client");
  }

  it.each(["s3cr3t/x%zz", "/s3cr3t", "1/s3cr3t", "1?s3cr3t", "1#s3cr3t", "a@s3cr3t/x", "a@s3cr3t,x", "a@x,s3cr3t"])(
    "is refused with the password %s, which is not percent-encoded",
    async (password) => {
      const err = await load(password).then(
        () => new Error("accepted"),
        (e: Error) => e,
      );
      expect(err.message).toBe("DATABASE_URL is not a valid address");
      expect(inspect(err)).not.toContain("s3cr3t");
    },
  );

  it.each(["%2F1%3F%23%40%2C", "a@b", "a,b"])(
    "is accepted with the password %s, which is read as it is meant",
    async (password) => {
      expect((await load(password)).db).toBeTruthy();
    },
  );
});

describe("the app", () => {
  // Named like a secret, and none.
  const noSecret: Record<string, string> = {
    IOGRID_API_KEY: "only in the code examples that the pages show",
  };

  it("has a file form for every secret it reads", () => {
    const read = new Set<string>();
    for (const f of readdirSync(path.join(app, "src"), { recursive: true })) {
      const p = path.join(app, "src", String(f));
      if (!/\.tsx?$/.test(p) || p.includes(`${path.sep}test${path.sep}`)) continue;
      const source = readFileSync(p, "utf8");
      for (const m of source.matchAll(/process\.env(?:\.|\[["'`])(\w+)/g)) read.add(m[1]!);
    }
    expect(read).toContain("IOGRID_SERVICE_TOKEN");
    const secret = /SECRET|TOKEN|PASS|KEY|CREDENTIAL|DSN|USER|DATABASE_URL|PRIVATE_KEY/;
    const forgotten = [...read].filter(
      (name) =>
        secret.test(name) &&
        !name.startsWith("NEXT_PUBLIC_") && // in the pages, for everybody to see
        !names.includes(name) &&
        !noSecret[name],
    );
    expect(forgotten).toEqual([]);
  });

  it("is started with the preload in its image", () => {
    const dockerfile = readFileSync(path.join(app, "Dockerfile"), "utf8");
    expect(dockerfile).toContain("COPY --from=build /app/settings-from-files.cjs ./");
    expect(dockerfile).toMatch(/^CMD \["node", "-r", "\.\/settings-from-files\.cjs", .*"server\.js"\]$/m);
  });

  it.each([
    "settings-from-files.cjs",
    "src/app/readyz/route.ts",
    "src/db/client.ts",
    "src/db/schema.ts",
    "src/db/sign-in-tables.ts",
    "src/db/tls.ts",
    "src/instrumentation.ts",
    "src/lib/address.ts",
    "src/lib/api.ts",
    "src/lib/auth-logger.ts",
    "src/lib/find-by-address.ts",
    "src/lib/google-oauth.ts",
    "src/lib/link-mail.ts",
    "src/lib/mail-server.ts",
    "src/lib/organization.ts",
    "src/lib/sign-in-mail.ts",
    "src/lib/sign-in-message.ts",
    "src/test/link-mail.test.ts",
    "src/test/settings-from-files.test.ts",
  ])("has the same %s in web and admin", (name) => {
    const [web, admin] = ["web", "admin"].map((a) =>
      readFileSync(path.join(app, "..", a, name), "utf8"),
    );
    expect(admin).toBe(web);
  });
});
