import { AEAD_AES_256_GCM, CipherSuite, KDF_HKDF_SHA256, KEM_DHKEM_X25519_HKDF_SHA256 } from "hpke";
import { base64url, calculateJwkThumbprint, compactVerify, errors, importJWK } from "jose";

/*
 * The customer's half of docs/contracts/room-v1.md in a browser: it checks the pass of a room and closes content
 * for that room. Nothing uses it yet, and nothing here opens an envelope: only the room can (daemon/crates/pass).
 *
 * HPKE is the library `hpke`, the signature is checked by `jose`; both use the cryptography of the browser. One
 * that is too old for X25519 or Ed25519 gets TooOld, and nothing is sent.
 */

const LEVELS = ["standard", "sealed", "encrypted-memory"] as const;
export type Level = (typeof LEVELS)[number];

/** Why a pass is refused: the words of the contract, section 4. */
export type Refusal =
  | "form"
  | "signature"
  | "early"
  | "old"
  | "order"
  | "run"
  | "key"
  | "level"
  | "checked"
  | "version";

export class Refused extends Error {
  constructor(readonly why: Refusal) {
    super(`The pass is refused: ${why}`);
    this.name = "Refused";
  }
}

/** This browser does not have the cryptography that is needed. */
export class TooOld extends Error {
  constructor(options?: ErrorOptions) {
    super("This browser is too old to close something for a room", options);
    this.name = "TooOld";
  }
}

/** What ioGrid says about the room of one run. */
export interface Pass {
  readonly id: string;
  /** In seconds since 1970. */
  readonly from: number;
  readonly until: number;
  readonly order: string;
  readonly run: string;
  readonly level: Level;
  /** ioGrid knows the person who owns the computer. It says nothing about the computer. */
  readonly checked: boolean;
  /** Of our program there. At the level `standard` it is only what the computer says. */
  readonly version: string;
  /** The public key of the room. */
  readonly room: string;
}

/** What is asked of a pass. The order is always compared; what is missing of the others is not asked. */
export interface Needs {
  order: string;
  run?: string;
  room?: string;
  level?: Level;
  checked?: boolean;
  version?: string;
}

/** Our public keys by their ids. */
export type Keys = ReadonlyMap<string, string>;

/** The text of each pass that was checked here. Nothing is closed for another one. */
const texts = new WeakMap<Pass, string>();

/** The bytes of base64url. It refuses a second way to write the same bytes. */
function bytesOf(text: unknown, length?: number): Uint8Array<ArrayBuffer> | undefined {
  if (typeof text !== "string") return undefined;
  try {
    const bytes = new Uint8Array(base64url.decode(text));
    const good = base64url.encode(bytes) === text && (length === undefined || bytes.length === length);
    return good ? bytes : undefined;
  } catch {
    return undefined;
  }
}

/** Reads the answer of GET /v1/rooms/keys. It leaves out a key of another kind, and one whose id is not its own. */
export async function readKeys(answer: unknown): Promise<Keys> {
  const keys = new Map<string, string>();
  const all = (answer as { keys?: unknown } | null)?.keys;
  for (const key of Array.isArray(all) ? all : []) {
    const { kty, crv, use, kid, x } = (key ?? {}) as Record<string, unknown>;
    if (kty !== "OKP" || crv !== "Ed25519" || use !== "sig" || typeof x !== "string" || !bytesOf(x, 32)) continue;
    if (kid === (await calculateJwkThumbprint({ kty, crv, x }))) keys.set(kid, x);
  }
  return keys;
}

const HEAD = /^\{"alg":"EdDSA","kid":"([A-Za-z0-9_-]{43})","typ":"iogrid-pass\+jwt"\}$/;
const ID = /^[0-9a-f]{32}$/;
const LONGEST_TEXT = 2048;
const LONGEST = 600;
/** How far the clock here may be behind ours. */
const AHEAD = 60;

/** The pass, if we have signed it and it is what is needed at `now`, in seconds since 1970. Else it throws Refused. */
export async function checkPass(text: string, keys: Keys, needs: Needs, now = Date.now() / 1000): Promise<Pass> {
  const pass = await signed(text, keys);
  const refuse = (why: Refusal, when: boolean) => {
    if (when) throw new Refused(why);
  };
  refuse("early", now < pass.from - AHEAD);
  refuse("old", !(now < pass.until));
  refuse("order", pass.order !== needs.order);
  refuse("run", !!needs.run && pass.run !== needs.run);
  refuse("key", !!needs.room && pass.room !== needs.room);
  if (needs.level) {
    const least = LEVELS.indexOf(needs.level);
    refuse("level", least < 0 || LEVELS.indexOf(pass.level) < least);
  }
  refuse("checked", !!needs.checked && !pass.checked);
  if (needs.version) refuse("version", !reaches(pass.version, needs.version));
  texts.set(pass, text);
  return pass;
}

/** It reads the body only when the signature is good. */
async function signed(text: string, keys: Keys): Promise<Pass> {
  const parts = text.split(".");
  const head = bytesOf(parts[0]);
  const id = head && HEAD.exec(new TextDecoder("utf-8", { ignoreBOM: true }).decode(head))?.[1];
  if (text.length > LONGEST_TEXT || parts.length !== 3 || !bytesOf(id, 32) || !bytesOf(parts[2], 64)) {
    throw new Refused("form");
  }
  const x = keys.get(id!);
  if (!x) throw new Refused("signature");
  let body: Uint8Array;
  try {
    const key = await importJWK({ kty: "OKP", crv: "Ed25519", x }, "EdDSA");
    body = (await compactVerify(text, key, { algorithms: ["EdDSA"] })).payload;
  } catch (e) {
    if (e instanceof errors.JWSSignatureVerificationFailed) throw new Refused("signature");
    throw new TooOld({ cause: e });
  }
  const pass = bytesOf(parts[1]) && read(body);
  if (!pass) throw new Refused("form");
  return pass;
}

const FIELDS = ["iss", "jti", "iat", "exp", "order", "run", "level", "checked", "version", "room"];

/**
 * Whether each field is there once and the times are written as whole numbers. JSON.parse does not say it: it takes
 * the last one of a field that comes twice, and 1.8e9 for 1800000000. `json` is an object that it has read.
 */
function writtenAsWeDo(json: string): boolean {
  const parts = json.match(/"(?:[^"\\]|\\.)*"|[{}[\]:,]|[^\s"{}[\]:,]+/g) ?? [];
  const seen: string[] = [];
  let depth = 0;
  for (const [i, part] of parts.entries()) {
    if (part === "}" || part === "]") depth--;
    if (depth === 1 && parts[i + 1] === ":") {
      const name = JSON.parse(part) as string;
      if (FIELDS.includes(name)) seen.push(name);
      if ((name === "iat" || name === "exp") && !/^\d+$/.test(parts[i + 2])) return false;
    }
    if (part === "{" || part === "[") depth++;
  }
  return seen.length === FIELDS.length && new Set(seen).size === FIELDS.length;
}

function read(body: Uint8Array): Pass | undefined {
  let b: Record<string, unknown> | null;
  let json: string;
  try {
    json = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(body);
    b = JSON.parse(json);
  } catch {
    return undefined;
  }
  if (typeof b !== "object" || b === null || !writtenAsWeDo(json)) return undefined;
  const { iss, jti, iat, exp, order, run, level, checked, version, room } = b;
  const isId = (v: unknown): v is string => typeof v === "string" && ID.test(v);
  const isTime = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) > 0;
  if (iss !== "iogrid" || !isId(jti) || !isId(order) || !isId(run) || !isTime(iat) || !isTime(exp)) return undefined;
  if (exp <= iat || exp - iat > LONGEST || typeof checked !== "boolean") return undefined;
  if (typeof version !== "string" || !numbers(version) || typeof room !== "string" || !bytesOf(room, 32)) return undefined;
  const known = LEVELS.find((l) => l === level);
  return known && Object.freeze({ id: jti, from: iat, until: exp, order, run, level: known, checked, version, room });
}

/** Reads `0.1.10`, and nothing else. */
function numbers(version: string): number[] | undefined {
  const parts = version.split(".");
  const good = parts.length === 3 && parts.every((p) => /^(0|[1-9]\d{0,4})$/.test(p) && Number(p) <= 65535);
  return good ? parts.map(Number) : undefined;
}

function reaches(version: string, least: string): boolean {
  const [have, need] = [numbers(version), numbers(least)];
  if (!have || !need) return false;
  const first = have.findIndex((n, i) => n !== need[i]);
  return first < 0 || have[first] > need[first];
}

/** How much content a piece holds. */
const PIECE = 16384;
/** So many pieces are put together at a time, so that the browser can lay them down outside of the memory. */
const TOGETHER = 1024;

/**
 * Closes content for the room of this pass, which must have come out of checkPass.
 *
 * An envelope does not say who closed it, so what works together belongs into one: which program, its arguments
 * and its settings.
 */
export async function closeForRoom(pass: Pass, content: Blob): Promise<Blob> {
  const text = texts.get(pass);
  if (!text) throw new Error("Nothing is closed for a pass that was not checked");
  const which = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)));
  return close("IOGRIDR1", `iogrid envelope 1 room\0${pass.run}`, which, bytesOf(pass.room, 32)!, content);
}

/**
 * Closes content for the key of an order, before anybody knows the computer. Whoever keeps the private half of
 * that key can read it: contract, section 8.
 */
export async function closeForOrder(order: string, publicKey: string, content: Blob): Promise<Blob> {
  const key = bytesOf(publicKey, 32);
  if (!ID.test(order) || !key) throw new Error("This is no id or no key of an order");
  return close("IOGRIDO1", `iogrid envelope 1 order\0${order}`, key, key, content);
}

async function close(
  mark: string,
  info: string,
  which: Uint8Array<ArrayBuffer>,
  publicKey: Uint8Array,
  content: Blob,
): Promise<Blob> {
  const suite = new CipherSuite(KEM_DHKEM_X25519_HKDF_SHA256, KDF_HKDF_SHA256, AEAD_AES_256_GCM);
  const utf8 = new TextEncoder();
  const { encapsulatedSecret, ctx } = await begin(suite, publicKey, joined(utf8.encode(info), which));
  let done = new Blob([utf8.encode(mark), which, new Uint8Array(encapsulatedSecret)]);
  let pieces: Uint8Array<ArrayBuffer>[] = [];
  for (let at = 0; ; at += PIECE) {
    const last = at + PIECE >= content.size;
    const piece = new Uint8Array(await content.slice(at, at + PIECE).arrayBuffer());
    pieces.push(new Uint8Array(await ctx.Seal(piece, Uint8Array.of(last ? 1 : 0))));
    if (last || pieces.length === TOGETHER) {
      done = new Blob([done, ...pieces]);
      pieces = [];
    }
    if (last) return done;
  }
}

async function begin(suite: CipherSuite, publicKey: Uint8Array, info: Uint8Array) {
  try {
    return await suite.SetupSender(await suite.DeserializePublicKey(publicKey), { info });
  } catch (e) {
    if (e instanceof Error && e.name === "NotSupportedError") throw new TooOld({ cause: e });
    throw e;
  }
}

function joined(a: Uint8Array, b: Uint8Array): Uint8Array {
  const out = new Uint8Array(a.length + b.length);
  out.set(a);
  out.set(b, a.length);
  return out;
}
