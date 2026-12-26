/**
 * The wallet page as the website ships it: the browser builds of @solana/web3.js, the
 * Solflare SDK and uuid, in the production bundle. The wallet's window and our own service
 * are stand-ins; nothing leaves the browser.
 */
import { expect, test, type Page } from "@playwright/test";
import { signIn } from "../session";

const ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
function base58(bytes: Uint8Array): string {
  let n = bytes.reduce((a, b) => a * 256n + BigInt(b), 0n);
  let out = "";
  for (; n > 0n; n /= 58n) out = ALPHABET[Number(n % 58n)] + out;
  return out;
}
const owner = base58(new Uint8Array(32).fill(7));
const signature = (n: number) => base58(new Uint8Array(64).fill(n));
const V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

async function standIns(page: Page) {
  const seen = { rpc: [] as string[], bound: [] as Record<string, string>[], wallet: [] as Record<string, unknown>[], errors: [] as string[] };
  page.on("pageerror", (e) => seen.errors.push(`${e.name}: ${e.message}`));

  await page.route("https://api.mainnet-beta.solana.com/**", (route) => {
    seen.rpc.push(route.request().url());
    return route.abort();
  });

  await page.exposeFunction("told", (m: Record<string, unknown>) => void seen.wallet.push(m));
  await page.route("https://connect.solflare.com/**", (route) =>
    route.fulfill({
      contentType: "text/html",
      body: `<script>
        const say = (data) => parent.postMessage({ channel: "solflareIframeToWalletAdapter", data }, "*");
        addEventListener("message", ({ data: m }) => {
          if (m.channel !== "solflareWalletAdapterToIframe") return;
          const text = m.data.params?.data && new TextDecoder().decode(new Uint8Array(Object.values(m.data.params.data)));
          window.told({ id: m.data.id, method: m.data.method, text });
          say({ type: "response", id: "of nobody", result: "${signature(9)}" });
          say({ type: "response", id: m.data.id, result: "${signature(1)}" });
        });
        say({ type: "event", event: { type: "connect", data: { publicKey: "${owner}" } } });
      </script>`,
    }),
  );

  await page.route("**/api/v1/account/wallets**", (route) => {
    const req = route.request();
    if (req.url().endsWith("/challenge")) return route.fulfill({ json: { nonce: "n-1", challenge: "iogrid asks: is this yours?", expiresAt: "2099-01-01T00:00:00Z" } });
    if (req.method() === "POST") {
      seen.bound.push(req.postDataJSON());
      return route.fulfill({ json: { walletAddress: owner, chain: "solana", boundAt: "2026-12-24T00:00:00Z" } });
    }
    return route.fulfill({ json: { wallets: [] } });
  });
  return seen;
}

for (const [kind, old] of [["a browser of today", false], ["a browser without crypto.randomUUID", true]] as const) {
  test(`${kind}: connects and signs`, async ({ page, context }) => {
    if (old) await page.addInitScript(() => Object.defineProperty(Crypto.prototype, "randomUUID", { value: undefined }));
    const seen = await standIns(page);
    await signIn(context, { id: "00000000-0000-4000-8000-000000000001", email: "wallet@iogrid.test" });
    await page.goto("/account/wallets");
    await page.getByTestId("wallet-connect-button").click();
    await page.getByRole("button", { name: /Solflare/ }).click();

    await expect(page.getByTestId("wallet-connect-button")).toHaveAttribute("data-connected", "true");
    await page.getByTestId("wallet-bind-button").click();
    await expect.poll(() => seen.bound.length).toBe(1);
    expect(seen.bound[0]).toEqual({ walletAddress: owner, nonce: "n-1", signature: signature(1) });
    expect(seen.wallet.map((m) => m.text)).toContain("iogrid asks: is this yours?");

    expect(seen.rpc, "the page says nothing about another network").toEqual([]);
    const ids = seen.wallet.map((m) => String(m.id));
    for (const id of ids) expect(id).toMatch(V4);
    expect(new Set(ids).size).toBe(ids.length);
    expect(seen.errors).toEqual([]);
  });
}
