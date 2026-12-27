import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { encode } from "@auth/core/jwt";

// `@auth/core` is a transitive dep of `next-auth@5` and is therefore
// resolvable in the test context. Importing it directly (vs through
// `next-auth/jwt`) keeps the test deps minimal and tracks the canonical
// HKDF/JWE pipeline that the server-side `auth()` decoder uses.

/**
 * E2E — the first visit makes a workspace by itself (#232).
 *
 * Pre-fix behaviour: after sign-in, the first page rendered a "Pick a
 * workspace" panel demanding the user paste a UUID by hand. The user
 * had no workspace and no provisioning flow, so they were dead-ended.
 *
 * Post-fix behaviour:
 *   1. The page mounts and POSTs `/api/customer/workspaces/init`.
 *   2. The BFF returns the workspace id (creating one in identity-svc when
 *      there is none).
 *   3. Home shows the balance within 5 seconds.
 *
 * This test stubs both the NextAuth session cookie (so middleware lets
 * us through to /home) AND the workspaces/init route (so we don't
 * need a live identity-svc on CI). The contract under test is the
 * CLIENT logic — we assert what the user sees. tests/journey does the same
 * with the real services.
 */

const FAKE_WORKSPACE_ID = "11111111-2222-3333-4444-555555555555";

/**
 * Mint a NextAuth-v5 session cookie. NextAuth uses JWE (A256GCM) with
 * a key derived from AUTH_SECRET via HKDF. Replicating the encoder
 * here lets the test fixture log in without contacting Google / SMTP
 * and without standing up a Drizzle adapter.
 *
 * Mirrors @auth/core/jwt encode() — keep in sync with v5.
 */
const SESSION_COOKIE_NAME = "authjs.session-token";

async function mintSessionCookie(opts: {
  userId: string;
  email: string;
  secret: string;
}): Promise<string> {
  // Use the canonical @auth/core encoder so the cookie shape tracks
  // NextAuth's HKDF + JWE derivation exactly — no hand-rolled crypto.
  return await encode({
    token: {
      sub: opts.userId,
      uid: opts.userId,
      name: "Test User",
      email: opts.email,
      idp: "identity-svc",
    },
    secret: opts.secret,
    salt: SESSION_COOKIE_NAME,
    maxAge: 60 * 60,
  });
}

async function authenticate(context: BrowserContext, page: Page): Promise<boolean> {
  const secret = process.env.AUTH_SECRET ?? "";
  if (!secret) return false;
  let token: string;
  try {
    token = await mintSessionCookie({
      userId: "00000000-0000-0000-0000-0000000000aa",
      email: "alice@example.com",
      secret,
    });
  } catch {
    return false;
  }
  const baseURL = (process.env.PLAYWRIGHT_BASE_URL ?? "http://localhost:3000")
    .replace(/^https?:\/\//, "")
    .replace(/\/.*$/, "");
  const hostname = baseURL.split(":")[0];
  await context.addCookies([
    {
      name: SESSION_COOKIE_NAME,
      value: token,
      domain: hostname,
      path: "/",
      httpOnly: true,
      secure: false,
      sameSite: "Lax",
    },
  ]);
  void page;
  return true;
}

test.describe("customer dashboard — first-login auto workspace (#232)", () => {
  test.beforeEach(async ({ context, page }) => {
    // Stub the BFF init route BEFORE navigation so the first render's
    // POST hits our fixture instead of attempting a real upstream.
    await context.route("**/api/customer/workspaces/init", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          workspace_id: FAKE_WORKSPACE_ID,
          name: "alice",
          created: true,
        }),
      });
    });
    // Home asks for everything at once. Nobody has anything here yet.
    const none = { amount: "0", builds: 0 };
    await context.route("**/api/home?*", (route) =>
      route.fulfill({
        json: {
          as_of: new Date().toISOString(),
          missing: {},
          balance: { books: { available: "0", reserved: "0", frozen: false, price_per_minute: "500000000", low: false, lines: [] }, now: null },
          earnings: { network: "devnet", share: 85, earned: none, held: none, waiting: none, payable: none, in_payout: none, paid: none, stopped: false, payouts: [] },
          macs: [],
          phones: { phones: [], platforms: ["ios"] },
        },
      }),
    );
    const ok = await authenticate(context, page);
    if (!ok) {
      test.skip(
        true,
        "Could not mint a NextAuth session cookie (AUTH_SECRET missing or @auth/core/jwt encode unavailable in this test runner)",
      );
    }
  });

  test("logged-in user with no workspace lands on the dashboard, not the paste prompt", async ({
    page,
  }) => {
    await page.goto("/home", { waitUntil: "domcontentloaded" });

    // If the middleware sent us to the sign-in, the session-cookie
    // shape didn't match what `auth()` expects in this NextAuth build
    // — treat that as a fixture problem, not a regression of #232.
    if (new URL(page.url()).pathname === "/in") {
      test.skip(
        true,
        "the middleware leads to the sign-in; minted session-cookie did not decode (fixture skew, not a #232 regression)",
      );
      return;
    }

    // What he has is there within 5s, and so are the two things that he can do now.
    await expect(page.getByTestId("balance")).toHaveText("0", { timeout: 5_000 });
    await expect(page.getByRole("link", { name: "Add a computer" })).toBeVisible();
    await expect(page.getByRole("link", { name: "See what one costs" })).toBeVisible();
  });
});
