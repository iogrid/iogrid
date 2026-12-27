// @vitest-environment node
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

import { AEAD_AES_256_GCM, CipherSuite, KDF_HKDF_SHA256, KEM_DHKEM_X25519_HKDF_SHA256 } from "hpke";
import { afterEach, describe, expect, it, vi } from "vitest";

import { checkPass, closeForOrder, closeForRoom, readKeys, Refused, TooOld, type Needs } from "@/lib/room";

/* The file that the tests in Go and Rust read, too: docs/contracts/room-v1.md. */
interface Envelope {
  name: string;
  made_by: string;
  private_key: string;
  run?: string;
  pass?: string;
  /** "key": the key of an order. */
  kind?: string;
  order?: string;
  length: number;
  sha256: string;
  envelope: string;
}
interface Vectors {
  keys: { keys: { kid: string; x: string }[] };
  passes: { name: string; now: number; needs: Needs; pass: string; refused?: string }[];
  envelopes: Envelope[];
  changed: { name: string; of: string; envelope?: string; take?: [number, number][]; flip?: number }[];
  cannot_close: string[];
}

const file = path.resolve(__dirname, "../../../docs/contracts/room-v1/vectors.json");
const vectors: Vectors = JSON.parse(readFileSync(file, "utf8"));
const good = vectors.passes.find((p) => p.name === "good")!;
const suite = new CipherSuite(KEM_DHKEM_X25519_HKDF_SHA256, KDF_HKDF_SHA256, AEAD_AES_256_GCM);

const raw = (text: string) => new Uint8Array(Buffer.from(text, "base64url"));
const text = (bytes: Uint8Array) => Buffer.from(bytes).toString("base64url");
const sha256 = (what: Uint8Array | string) => createHash("sha256").update(what);
const bytes = async (blob: Blob) => new Uint8Array(await blob.arrayBuffer());

/** Opens as the entry says. Only the room does that; it is here for the tests. */
async function open(e: Envelope, envelope: Uint8Array): Promise<Uint8Array> {
  // Extractable, because the library needs the public half, and Node 22 gives it only that way.
  const key = await suite.DeserializePrivateKey(raw(e.private_key), true);
  const order = e.order !== undefined;
  const which = order
    ? await suite.SerializePublicKey((await publicOf(e.private_key)) as never)
    : new Uint8Array(sha256(e.pass!).digest());
  const isKey = e.kind === "key";
  const head = Buffer.concat([Buffer.from(order ? "IOGRIDO1" : isKey ? "IOGRIDK1" : "IOGRIDR1"), which]);
  if (envelope.length < 72 || Buffer.compare(head, envelope.subarray(0, 40)) !== 0) throw new Error("not for us");
  const words = order ? `iogrid envelope 1 order\0${e.order}` : `iogrid envelope 1 ${isKey ? "key" : "room"}\0${e.run}`;
  const info = new Uint8Array(Buffer.concat([Buffer.from(words), which]));
  const ctx = await suite.SetupRecipient(key, envelope.slice(40, 72), { info });
  const out: Uint8Array[] = [];
  for (let at = 72; ; at += 16400) {
    const last = at + 16400 >= envelope.length;
    const piece = await ctx.Open(envelope.slice(at, at + 16400), Uint8Array.of(last ? 1 : 0));
    if (piece.length === 0 && out.length > 0) throw new Error("an empty piece after others");
    out.push(piece);
    if (last) return new Uint8Array(Buffer.concat(out));
  }
}

/** The public half of a private key of X25519, by way of its PKCS #8 form. */
async function publicOf(privateKey: string) {
  const pkcs8 = Buffer.concat([Buffer.from("302e020100300506032b656e04220420", "hex"), raw(privateKey)]);
  const key = await crypto.subtle.importKey("pkcs8", pkcs8, "X25519", true, ["deriveBits"]);
  const { kty, crv, x } = await crypto.subtle.exportKey("jwk", key);
  return crypto.subtle.importKey("jwk", { kty, crv, x }, "X25519", true, []);
}

async function goodPass() {
  return checkPass(good.pass, await readKeys(vectors.keys), good.needs, good.now);
}

afterEach(() => vi.restoreAllMocks());

describe("the pass of a room", () => {
  it.each(vectors.passes)("$name: $refused", async ({ now, needs, pass, refused }) => {
    const got = await checkPass(pass, await readKeys(vectors.keys), needs, now).then(
      () => "",
      (e) => (e instanceof Refused ? e.why : String(e)),
    );
    expect(got).toBe(refused ?? "");
  });

  it("is refused without our keys, and by a key whose id is not its own", async () => {
    const [ours, next] = vectors.keys.keys;
    for (const keys of [{}, null, { keys: [] }, { keys: [{ ...next, kid: ours.kid }] }, { keys: [null, { ...ours, use: "enc" }] }]) {
      const read = await readKeys(keys);
      expect(read.size).toBe(0);
      await expect(checkPass(good.pass, read, good.needs, good.now)).rejects.toThrow("signature");
    }
  });

  it("is not called a false one when the browser is too old", async () => {
    vi.spyOn(crypto.subtle, "importKey").mockRejectedValue(new DOMException("no", "NotSupportedError"));
    await expect(goodPass()).rejects.toThrow(TooOld);
  });
});

describe("the closed envelope", () => {
  it.each(vectors.envelopes)("$name, made by $made_by", async (e) => {
    const content = await open(e, raw(e.envelope));
    expect(content.length).toBe(e.length);
    expect(sha256(content).digest("hex")).toBe(e.sha256);
  });

  it.each(vectors.changed)("changed: $name", async (c) => {
    const of = vectors.envelopes.find((e) => e.name === c.of)!;
    const whole = raw(of.envelope);
    const envelope = c.envelope
      ? raw(c.envelope)
      : new Uint8Array(Buffer.concat((c.take ?? []).map(([from, to]) => whole.subarray(from, to))));
    if (c.flip !== undefined) envelope[c.flip] ^= 1;
    expect(text(envelope)).not.toBe(of.envelope);
    await expect(open(of, envelope)).rejects.toThrow();
  });

  it("has the pieces of the contract at each length", async () => {
    const pass = await goodPass();
    const of = vectors.envelopes.find((e) => e.pass === good.pass)!;
    for (const length of [0, 1, 16383, 16384, 16385, 2 * 16384, 1025 * 16384 + 5]) {
      const content = new Uint8Array(length).map((_, i) => i % 251);
      const envelope = await bytes(await closeForRoom(pass, new Blob([content])));
      expect(envelope.length).toBe(72 + length + 16 * Math.max(1, Math.ceil(length / 16384)));
      expect(Buffer.compare(await open(of, envelope), content)).toBe(0);
    }
  });

  it("is never the same twice", async () => {
    const pass = await goodPass();
    const [a, b] = [await closeForRoom(pass, new Blob(["x"])), await closeForRoom(pass, new Blob(["x"]))];
    expect(text(await bytes(a))).not.toBe(text(await bytes(b)));
  });

  it("is closed only for a pass that was checked, as it was", async () => {
    const pass = await goodPass();
    await expect(closeForRoom({ ...pass }, new Blob(["x"]))).rejects.toThrow("not checked");
    expect(() => Object.assign(pass, { run: "ffeeddccbbaa99887766554433221100" })).toThrow();
  });

  it.each(vectors.cannot_close)("is not closed for the weak key %s", async (weak) => {
    await expect(closeForOrder("0123456789abcdef0123456789abcdef", weak, new Blob(["x"]))).rejects.toThrow();
  });

  it("is not closed when a part of the content cannot be read", async () => {
    const content = new Blob([new Uint8Array(20000)]);
    vi.spyOn(Blob.prototype, "slice").mockReturnValue({ arrayBuffer: () => Promise.reject(new Error("the file has changed")) } as never);
    await expect(closeForRoom(await goodPass(), content)).rejects.toThrow("the file has changed");
  });

  it("says that the browser is too old", async () => {
    const pass = await goodPass();
    for (const name of ["importKey", "generateKey"] as const) {
      vi.spyOn(crypto.subtle, name).mockRejectedValue(new DOMException("no", "NotSupportedError"));
    }
    await expect(closeForRoom(pass, new Blob(["x"]))).rejects.toThrow(TooOld);
  });
});

/** Writes envelopes of this side for the vectors, when ROOM_VECTORS names a file. */
it.runIf(process.env.ROOM_VECTORS)("makes its envelopes", async () => {
  const words = "closed in a browser";
  const entry = async (name: string, privateKey: string, closed: Blob, more: Partial<Envelope>) => ({
    name,
    made_by: "typescript",
    private_key: privateKey,
    ...more,
    length: words.length,
    sha256: sha256(words).digest("hex"),
    envelope: text(await bytes(closed)),
  });
  const pass = await goodPass();
  const order = vectors.envelopes.find((e) => e.name === "for an order")!;
  const orderKey = text(await suite.SerializePublicKey((await publicOf(order.private_key)) as never));
  const room = vectors.envelopes.find((e) => e.pass === good.pass)!;
  writeFileSync(
    process.env.ROOM_VECTORS!,
    JSON.stringify([
      await entry("a few words from TypeScript", room.private_key, await closeForRoom(pass, new Blob([words])), {
        run: pass.run,
        pass: good.pass,
      }),
      await entry("for an order, from TypeScript", order.private_key, await closeForOrder(order.order!, orderKey, new Blob([words])), {
        order: order.order,
      }),
    ]),
  );
});
