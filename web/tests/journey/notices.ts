/**
 * Stands in for the notification service of the platform, which mails the sign-in
 * codes. It knows one pod, by its token, and refuses every field that it does not know.
 */
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { setTimeout as sleep } from "node:timers/promises";

export async function startNotices(token: string) {
  const state = {
    url: "",
    /** The mails with a code, the newest last. */
    sent: [] as { to: string; code: string }[],
    /** While true, nobody hears a word. */
    silent: false,
    close: () => {
      server.closeAllConnections();
      server.close();
    },
    /** Waits for the next code for this address. */
    async code(to: string, after = 0): Promise<string> {
      for (const end = Date.now() + 15_000; Date.now() < end; await sleep(100)) {
        const found = state.sent.slice(after).findLast((mail) => mail.to === to);
        if (found) return found.code;
      }
      throw new Error(`no code for ${to} came`);
    },
  };
  const names = new Set<string>();
  const server = createServer(async (req, res) => {
    let body = "";
    for await (const part of req) body += part;
    if (state.silent) return;
    const say = (status: number, what: object) => res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(what));
    if (req.headers.authorization !== `Bearer ${token}`) return say(401, { error: "unauthenticated" });
    if (req.method === "GET") return say(404, { error: "not-found" });
    const { notice, to, language, values, expiresAt, ...unknown } = JSON.parse(body);
    const left = Date.parse(expiresAt) - Date.now();
    const good =
      req.url === "/v1/notices" &&
      Object.keys(unknown).length === 0 &&
      /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/.test(String(req.headers["idempotency-key"])) &&
      notice === "sign-in-code" &&
      language === "en" &&
      /^[0-9]{6}$/.test(values.code) &&
      values.validMinutes === 10 &&
      left > 0 &&
      left <= 15 * 60_000;
    if (!good) return say(422, { error: "invalid-values" });
    const name = String(req.headers["idempotency-key"]);
    if (!names.has(name)) state.sent.push({ to: to.mail, code: values.code });
    names.add(name);
    say(202, { id: name, state: "sent", updatedAt: new Date().toISOString() });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  state.url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  return state;
}
