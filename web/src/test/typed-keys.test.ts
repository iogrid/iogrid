// @vitest-environment node
import { createPublicKey, generateKeyPairSync } from "node:crypto";

import { expect, it } from "vitest";

import { readApple, readGoogle } from "@/lib/typed-keys";

// Who may type them in, what is stored and what is said is in tests/journey/google-apple.journey.ts.

const pem = (curve: string) =>
  generateKeyPairSync("ec", { namedCurve: curve }).privateKey.export({ type: "pkcs8", format: "pem" }).toString();
const KEY = pem("prime256v1");
const form = (fields: Record<string, string | File>) => {
  const form = new FormData();
  for (const [name, value] of Object.entries(fields)) form.set(name, value);
  return form;
};

const GOOGLE = { "client-id": "123-abc.apps.googleusercontent.com", "client-secret": "GOCSPX-a_secret-of-28-letters" };

it("takes the two values of Google, also with the space that a copy brings along", () => {
  expect(readGoogle(form({ ...GOOGLE, "client-id": ` ${GOOGLE["client-id"]}\n` }))).toEqual({
    clientId: GOOGLE["client-id"],
    clientSecret: GOOGLE["client-secret"],
  });
});

it.each([
  ["nothing", { "client-id": "", "client-secret": "" }, "not the Client ID"],
  ["the two in the wrong fields", { "client-id": GOOGLE["client-secret"], "client-secret": GOOGLE["client-id"] }, "not the Client ID"],
  ["the ID twice", { ...GOOGLE, "client-secret": GOOGLE["client-id"] }, "not the whole Client secret"],
  ["a secret that Google hides", { ...GOOGLE, "client-secret": "****************abcd" }, "not the whole Client secret"],
  ["half a secret", { ...GOOGLE, "client-secret": "GOCSPX-" }, "not the whole Client secret"],
])("says what is wrong with %s of Google, and repeats nothing", (_what, fields, words) => {
  const said = readGoogle(form(fields));
  expect(said).toContain(words);
  for (const typed of Object.values(fields).filter(Boolean)) expect(said).not.toContain(typed);
});

const file = (content: string, name = "AuthKey_KEY0000001.p8", type = "") => new File([content], name, { type });
const APPLE = { file: file(KEY), "services-id": "org.example.web", "key-id": "KEY0000001", "team-id": "TEAM000001" };
const READ = { clientId: "org.example.web", keyId: "KEY0000001", teamId: "TEAM000001", pem: KEY };

it("takes the file of Apple whatever the device says that it is, and small letters", async () => {
  expect(await readApple(form(APPLE))).toEqual(READ);
  for (const type of ["application/octet-stream", "text/plain", "application/x-pkcs8", "image/jpeg"]) {
    expect(await readApple(form({ ...APPLE, file: file(KEY, "AuthKey_KEY0000001 2.p8.txt", type), "team-id": " team000001 " }))).toEqual(READ);
  }
  expect(await readApple(form({ ...APPLE, file: file(KEY.replaceAll("\n", "\r\n"), "key") }))).toEqual(READ);
});

it.each([
  ["no file", { file: "" }, "Choose the file"],
  ["an empty file", { file: file("") }, "not the file"],
  ["a photo", { file: file("\u0000\u0001", "IMG_0001.HEIC", "image/heic") }, "not the file"],
  ["a file that is far too large", { file: file(KEY + " ".repeat(5_000)) }, "not the file"],
  ["half a key", { file: file(KEY.slice(0, 80)) }, "not the file"],
  ["a key on another curve", { file: file(pem("secp384r1")) }, "not the file"],
  ["the public key", { file: file(createPublicKey(KEY).export({ type: "spki", format: "pem" }).toString()) }, "not the file"],
  ["the ID of another key", { "key-id": "KEY0000002" }, "not the one of this file"],
  ["a short Key ID", { "key-id": "KEY1" }, "Key ID has ten"],
  ["the two IDs in the wrong fields", { "key-id": "TEAM000001", "team-id": "KEY0000001" }, "not the one of this file"],
  ["the Key ID twice", { "team-id": "KEY0000001" }, "are the same"],
  ["a name as Team ID", { "team-id": "A Team" }, "Team ID has ten"],
  ["a word as Services ID", { "services-id": "iogrid" }, "not the Services ID"],
])("says what is wrong with %s of Apple, and repeats nothing", async (_what, wrong, words) => {
  const fields = { ...APPLE, ...wrong };
  const said = await readApple(form(fields as Record<string, string | File>));
  expect(said).toContain(words);
  for (const name of ["services-id", "key-id", "team-id"] as const) expect(said).not.toContain(fields[name]);
  expect(said).not.toContain("BEGIN");
});
