/**
 * Google and Apple, made up: at their own names, with keys of their own, and as strict as they
 * are about the client that asks. A test says before each sign-in who signs in there, and what is
 * wrong with the answer.
 */
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, generateKeyPairSync, type KeyObject, randomUUID, sign, verify } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import https from "node:https";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";

const HOSTS = ["accounts.google.com", "oauth2.googleapis.com", "www.googleapis.com", "appleid.apple.com"];
const GOOGLE = { clientId: "a-client.apps.googleusercontent.com", clientSecret: "GOCSPX-the_secret-of-Google" };
const APPLE = { clientId: "org.example.web", teamId: "TEAM000001", keyId: "KEY0000001" };

export interface Answer {
  /** What the token says beside the usual, or instead of it. */
  claims: Record<string, unknown>;
  /** What Apple sends beside the token, the first time only. */
  user?: unknown;
  /** Signed by somebody else, who uses the name of the right key. */
  forged?: boolean;
  /** An answer without a code. */
  error?: string;
}

const json = (part: string) => JSON.parse(Buffer.from(part, "base64url").toString()) as Record<string, unknown>;
const part = (value: unknown) => Buffer.from(JSON.stringify(value)).toString("base64url");
const html = (text: string) => text.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;");

export async function startIssuers() {
  const tmp = mkdtempSync(path.join(tmpdir(), "issuers-"));
  const cert = path.join(tmp, "issuers.crt");
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=made up", "-addext", `subjectAltName=${HOSTS.map((h) => `DNS:${h}`).join()}`, "-keyout", `${cert}.key`, "-out", cert], { stdio: "pipe" });
  const [right, wrong] = [0, 1].map(() => generateKeyPairSync("rsa", { modulusLength: 2048 }));
  const ofApple = generateKeyPairSync("ec", { namedCurve: "prime256v1" });
  const token = (claims: object, by: KeyObject) => {
    const text = `${part({ alg: "RS256", kid: "a-key" })}.${part(claims)}`;
    return `${text}.${sign("sha256", Buffer.from(text), by).toString("base64url")}`;
  };

  const grants = new Map<string, Record<string, string> & { answer?: never }>();
  const answers = new Map<string, Answer>();
  const issuers = {
    /** Who signs in next. */
    next: undefined as Answer | undefined,
    /** What the website did not do as they want it. */
    problems: [] as string[],
    /** The form that Apple's page sent last. */
    form: "",
    /** The nonce of the last question. */
    nonce: "",
  };

  /** What Apple checks about the password that the website has made. */
  function appleSecret(secret = "") {
    const [head = "", body = "", signature = ""] = secret.split(".");
    const text = Buffer.from(`${head}.${body}`);
    if (!verify("sha256", text, { key: createPublicKey(ofApple.privateKey), dsaEncoding: "ieee-p1363" }, Buffer.from(signature, "base64url"))) return false;
    const { alg, kid } = json(head);
    const { iss, sub, aud, iat, exp } = json(body);
    const now = Date.now() / 1_000;
    return (
      alg === "ES256" && kid === APPLE.keyId && iss === APPLE.teamId && sub === APPLE.clientId && aud === "https://appleid.apple.com" &&
      Number(iat) <= now + 1 && Number(exp) > now && Number(exp) - Number(iat) <= 300
    );
  }

  const server = https.createServer({ key: readFileSync(`${cert}.key`), cert: readFileSync(cert) }, async (req, res) => {
    let body = "";
    for await (const d of req) body += d;
    const url = new URL(req.url!, `https://${req.headers.host}`);
    const say = (value: unknown, status = 200) => {
      res.writeHead(status, { "content-type": "application/json" });
      res.end(JSON.stringify(value));
    };
    const page = (form: string) => {
      res.writeHead(200, { "content-type": "text/html" });
      res.end(`<!doctype html><title>Made up</title>${form}`);
    };
    const button = (action: string, method: string, fields: Record<string, string>) =>
      `<form action="${html(action)}" method="${method}">${Object.entries(fields).map(([k, v]) => `<input type="hidden" name="${k}" value="${html(v)}">`).join("")}<button>Go on</button></form>`;

    switch (url.hostname + url.pathname) {
      case "accounts.google.com/.well-known/openid-configuration":
        return say({
          issuer: "https://accounts.google.com",
          authorization_endpoint: "https://accounts.google.com/o/oauth2/v2/auth",
          token_endpoint: "https://oauth2.googleapis.com/token",
          userinfo_endpoint: "https://www.googleapis.com/userinfo",
          jwks_uri: "https://www.googleapis.com/oauth2/v3/certs",
          response_types_supported: ["code"],
          subject_types_supported: ["public"],
          id_token_signing_alg_values_supported: ["RS256"],
          code_challenge_methods_supported: ["plain", "S256"],
          authorization_response_iss_parameter_supported: true,
        });
      case "appleid.apple.com/.well-known/openid-configuration":
        return say({
          issuer: "https://appleid.apple.com",
          authorization_endpoint: "https://appleid.apple.com/auth/authorize",
          token_endpoint: "https://appleid.apple.com/auth/token",
          jwks_uri: "https://appleid.apple.com/auth/keys",
          response_types_supported: ["code"],
          response_modes_supported: ["query", "fragment", "form_post"],
          subject_types_supported: ["pairwise"],
          id_token_signing_alg_values_supported: ["RS256"],
          token_endpoint_auth_methods_supported: ["client_secret_post"],
        });
      case "www.googleapis.com/oauth2/v3/certs":
      case "appleid.apple.com/auth/keys":
        return say({ keys: [{ ...right!.publicKey.export({ format: "jwk" }), kid: "a-key", alg: "RS256", use: "sig" }] });

      // The page of the person, with one button.
      case "accounts.google.com/o/oauth2/v2/auth":
      case "appleid.apple.com/auth/authorize": {
        const q = Object.fromEntries(url.searchParams);
        const apple = url.hostname === "appleid.apple.com";
        const answer = issuers.next!;
        const code = randomUUID();
        if (q.client_id !== (apple ? APPLE : GOOGLE).clientId) issuers.problems.push("the client");
        // Apple gives name and address only for a form.
        if (apple && (q.response_mode !== "form_post" || q.scope !== "name email" || !q.nonce || !q.state)) issuers.problems.push(`the question: ${url.search}`);
        grants.set(code, { ...q, host: url.hostname });
        answers.set(code, answer);
        issuers.nonce = q.nonce ?? "";
        const fields: Record<string, string> = { ...(q.state && { state: q.state }), ...(!apple && { iss: "https://accounts.google.com" }) };
        if (answer.error) fields.error = answer.error;
        else fields.code = code;
        if (apple && answer.user) fields.user = JSON.stringify(answer.user);
        const form = button(q.redirect_uri!, apple ? "post" : "get", fields);
        if (apple) issuers.form = form;
        return page(form);
      }
      case "appleid.apple.com/again":
        return page(issuers.form);

      case "oauth2.googleapis.com/token":
      case "appleid.apple.com/auth/token": {
        const form = Object.fromEntries(new URLSearchParams(body));
        const apple = url.hostname === "appleid.apple.com";
        const grant = grants.get(form.code ?? "");
        const answer = answers.get(form.code ?? "");
        grants.delete(form.code ?? "");
        const basic = Buffer.from(req.headers.authorization?.replace("Basic ", "") ?? "", "base64").toString();
        const wrongs = [
          !grant && "the code",
          form.grant_type !== "authorization_code" && "the kind of the grant",
          form.redirect_uri !== grant?.redirect_uri && "the return address",
          apple
            ? !(form.client_id === APPLE.clientId && appleSecret(form.client_secret)) && "the client and its password"
            : basic !== `${encodeURIComponent(GOOGLE.clientId)}:${encodeURIComponent(GOOGLE.clientSecret).replaceAll("%20", "+")}` && "the client and its secret",
          !apple && createHash("sha256").update(form.code_verifier ?? "").digest("base64url") !== grant?.code_challenge && "the PKCE verifier",
        ].filter((what) => typeof what === "string");
        if (wrongs.length) {
          issuers.problems.push(...wrongs);
          return say({ error: "invalid_grant" }, 400);
        }
        const now = Math.floor(Date.now() / 1_000);
        const claims = {
          iss: apple ? "https://appleid.apple.com" : "https://accounts.google.com",
          aud: grant!.client_id,
          iat: now,
          exp: now + 3_600,
          ...(grant!.nonce && { nonce: grant!.nonce }),
          // A company's mailbox at Google.
          ...(!apple && { hd: "example.org" }),
          ...answer!.claims,
        };
        return say({
          access_token: randomUUID(),
          token_type: "Bearer",
          expires_in: 3_600,
          id_token: token(claims, (answer!.forged ? wrong : right)!.privateKey),
        });
      }
      default:
        issuers.problems.push(`${req.method} ${url.href}`);
        return say({}, 404);
    }
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const { port } = server.address() as AddressInfo;

  // The folder with the keys, as the pod has it. It begins empty.
  const keys = path.join(tmp, "keys");
  mkdirSync(keys);
  const files = {
    Google: { "google-client-id": GOOGLE.clientId, "google-client-secret": GOOGLE.clientSecret },
    Apple: {
      "apple-services-id": APPLE.clientId,
      "apple-team-id": APPLE.teamId,
      "apple-key-id": APPLE.keyId,
      "apple-key.p8": ofApple.privateKey.export({ type: "pkcs8", format: "pem" }).toString(),
    },
  };

  return Object.assign(issuers, {
    /** What the consoles of the two give out, by the names of the files. */
    files,
    /** For the website, so that it finds these two and the keys for them. */
    env: {
      NODE_OPTIONS: `--require ${path.join(__dirname, "to-issuers.cjs")}`,
      NODE_EXTRA_CA_CERTS: cert,
      MADE_UP_ISSUERS: [port, ...HOSTS].join(" "),
      IOGRID_SIGN_IN_DIR: keys,
    },
    /** For the browser. */
    browserArgs: [`--host-resolver-rules=${HOSTS.map((h) => `MAP ${h}:443 127.0.0.1:${port}`).join()}`],
    store(whose: keyof typeof files) {
      for (const [name, value] of Object.entries(files[whose])) writeFileSync(path.join(keys, name), value);
    },
    remove(whose: keyof typeof files) {
      for (const name of Object.keys(files[whose])) unlinkSync(path.join(keys, name));
    },
    stop() {
      server.closeAllConnections();
      server.close();
      rmSync(tmp, { recursive: true, force: true });
    },
  });
}
