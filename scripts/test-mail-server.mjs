#!/usr/bin/env node
// Tests how the mail server of built-app.mjs reads a mail: `node scripts/test-mail-server.mjs`.

import assert from "node:assert/strict";
import net from "node:net";
import { test } from "node:test";

import { eventually, startMailServer } from "./built-app.mjs";

/**
 * Sends a mail as it stands here, and returns what the server has kept of it.
 * @param {string[]} lines
 */
async function read(...lines) {
  const server = await startMailServer();
  const c = net.connect(server.port, "127.0.0.1");
  const text = lines.join("\r\n").replace(/^\./gm, "..");
  c.write(`EHLO test\r\nMAIL FROM:<a@example.org>\r\nRCPT TO:<b@example.org>\r\nDATA\r\n${text}\r\n.\r\nQUIT\r\n`);
  try {
    return (await eventually("the mail", () => server.mails[0], 10)).text;
  } finally {
    c.destroy();
    server.close();
  }
}

const TOKEN = /(?<=[?&]token=)[^&\s"<>]+/g;

/** @param {string[]} headers @param {string} text */
const part = (headers, text) => ["--a-boundary", ...headers, "", text];
const PLAIN = 'Content-Type: text/plain; charset="utf-8"';
const HTML = 'Content-Type: text/html; charset="utf-8"';
const QUOTED = "Content-Transfer-Encoding: quoted-printable";

// The mails of our Go services with two parts: coordinator/shared/mail.
test("a part that names no encoding stays as it is", async () => {
  for (const token of ["3Dabc", "3D3Dabc", "C3BCabc", "abc"]) {
    const link = `http://127.0.0.1/complete?return_to=%2F&token=${token}`;
    const mail = await read(
      'Content-Type: multipart/alternative; boundary="a-boundary"',
      "",
      ...part([PLAIN], link),
      ...part([HTML], `<a href="${link}">`),
      "--a-boundary--",
    );
    assert.deepEqual(mail.match(TOKEN), [token, token]);
  }
});

// The mails of the websites: nodemailer breaks long lines and folds the headers.
test("quoted-printable is decoded, all of it", async () => {
  const mail = await read(
    "Subject: =?UTF-8?Q?Gr=C3=BC=C3=9Fe?=",
    "Content-Type: multipart/alternative;",
    ' boundary="a-boundary"',
    "",
    ...part([PLAIN, QUOTED], "Gr=C3=BC=c3=9fe=2E =E2=82=\r\n=AC http://localhost/?a=3D1&token=3D3Dab=\r\ncd=3D3D"),
    ...part([HTML, "content-transfer-encoding: Quoted-Printable"], "token &amp; token=3D3D"),
    ...part([PLAIN], "a part between: ?token=3D"),
    ...part([PLAIN, "Content-Transfer-Encoding: base64"], Buffer.from("Grüße ?token=3D").toString("base64")),
    "--a-boundary--",
    "after the end",
  );
  assert.ok(mail.startsWith("Subject: =?UTF-8?Q?Gr=C3=BC=C3=9Fe?=\n"), mail);
  assert.match(mail, /\nGrüße\. € http:\/\/localhost\/\?a=1&token=3Dabcd=3D\n/);
  assert.match(mail, /\ntoken &amp; token=3D\n/);
  assert.match(mail, /\na part between: \?token=3D\n/);
  assert.match(mail, /\nGrüße \?token=3D$/);
});

test("a mail without parts", async () => {
  assert.equal(await read("To: b@example.org", "", "?token=3Dab", "", ".one dot"), "To: b@example.org\n\n?token=3Dab\n\n.one dot");
  assert.equal(await read("To: b@example.org", QUOTED, "", "?token=3D3D=", "ab"), `To: b@example.org\n${QUOTED}\n\n?token=3Dab`);
  assert.equal(await read("only a header: x"), "only a header: x");
});
