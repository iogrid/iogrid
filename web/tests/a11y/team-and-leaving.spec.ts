import AxeBuilder from "@axe-core/playwright";
import { expect, type Page, test } from "@playwright/test";

import { signIn } from "../session";

/**
 * Accessibility of /you/team and /you/leave in their states, at a computer and at a mobile, by day
 * and by night: no finding of axe that is serious or critical, and nothing wider than the screen.
 *
 * PICTURES=<folder> also keeps a picture of each.
 */

const ME = "00000000-0000-4000-8000-0000000000aa";
const OWN = "11111111-1111-4111-8111-111111111111";
const THEIRS = "22222222-2222-4222-8222-222222222222";

const member = (n: number, mail: string, role: number) => ({
  membership: { user_id: { value: n ? `00000000-0000-4000-8000-00000000000${n}` : ME }, role },
  primary_email: mail,
});
const now = Date.now();
const at = (days: number) => new Date(now + days * 86_400_000).toISOString();

const alone = [member(0, "alice@example.com", 1)];
const five = [
  member(0, "alice@example.com", 1),
  member(1, "bob@example.com", 2),
  member(2, "carol.with.a.very.long.name.indeed@department.example.com", 4),
  member(3, "dan@example.com", 4),
];
const leaving = (more: object) => ({
  leaving: null,
  workspaces: [{ id: OWN, name: "alice", others: 0, closed: false }],
  open: { orders: 0, topups: 0, payouts: 0, subscription: false, balance: "0", earned: "0" },
  ...more,
});
const busy = { orders: 1, topups: 1, payouts: 1, subscription: true, balance: "177850000000", earned: "1280000000" };

interface State {
  path: string;
  /** The heading once everything is there. */
  says: string | RegExp;
  answers: Record<string, unknown>;
  then?: (page: Page) => Promise<void>;
}

const STATES: Record<string, State> = {
  "team-owner": {
    path: "/you/team",
    says: "4 people use my balance.",
    answers: {
      [`/api/v1/workspaces/${OWN}/members`]: { members: five },
      [`/api/v1/workspaces/${OWN}/invitations`]: { invitations: [{ id: "i", address: "erin@example.com", role: "READ_ONLY", asked_at: at(-2) }], opens: true },
      "/api/v1/customer/api-keys": { keys: [{ id: "k", label: "ci", created_at: at(-40), no_maker: true }, { id: "l", label: "mine", created_at: at(-3) }] },
    },
    then: async (page) => {
      await expect(page.getByText(/One key here does not say who made it/)).toBeVisible();
    },
  },
  "team-of-a-guest": {
    path: "/you/team",
    says: "Only you use your balance.",
    answers: {
      [`/api/v1/workspaces/${OWN}/members`]: { members: alone },
      [`/api/v1/workspaces/${OWN}/invitations`]: { invitations: [], opens: false },
    },
    then: async (page) => {
      await page.getByLabel("Their mail address").fill("erin@example.com");
      await page.getByRole("button", { name: "Ask them in" }).click();
      await expect(page.getByText(/They need an account here/)).toBeVisible();
    },
  },
  "you-mails": {
    path: "/you",
    says: "Test User",
    answers: { "/api/v1/account/notifications": { prefs: { grid_low: { email: false } }, mails: true } },
    then: async (page) => {
      await expect(page.getByRole("switch", { name: "My GRID are nearly used up" })).toHaveAttribute("aria-checked", "false");
    },
  },
  "team-asked-me": {
    path: "/you/team",
    says: "Only you use your balance.",
    answers: {
      "/api/v1/invitations": { invitations: [{ id: "t", workspace: "Garden", role: "ADMIN", from: "zoe@example.com", asked_at: at(-1) }] },
      [`/api/v1/workspaces/${OWN}/members`]: { members: alone },
    },
  },
  "team-member": {
    path: `/you/team?workspace=${THEIRS}`,
    says: "3 people use the balance of Garden.",
    answers: {
      [`/api/v1/workspaces/${THEIRS}/members`]: { members: [member(1, "zoe@example.com", 1), member(2, "bob@example.com", 2), member(0, "alice@example.com", 4)] },
    },
    then: async (page) => {
      await page.getByRole("button", { name: /^Leave/ }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
    },
  },
  "leave-first": {
    path: "/you/leave",
    says: "Delete my account",
    answers: { "/api/v1/me/leaving": leaving({ workspaces: [{ id: OWN, name: "alice", others: 3, closed: false }], open: busy }) },
  },
  "leave-sheet": {
    path: "/you/leave",
    says: "Delete my account",
    answers: { "/api/v1/me/leaving": leaving({ open: { ...leaving({}).open, balance: "3000000000" } }) },
    then: async (page) => {
      await page.getByRole("checkbox", { name: /^I give up 3 GRID/ }).check();
      await page.getByRole("button", { name: "Delete my account" }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
    },
  },
  "leave-asked": {
    path: "/you/leave",
    says: /^Your account goes: /,
    answers: { "/api/v1/me/leaving": leaving({ leaving: { asked_at: at(0), ends_at: at(7), gives_up: "0", held: "", begun: false } }) },
  },
  "leave-held": {
    path: "/you/leave",
    says: "Your account is still here.",
    answers: {
      "/api/v1/me/leaving": leaving({
        leaving: { asked_at: at(-8), ends_at: at(-1), gives_up: "0", held: "balance", begun: false },
        open: { ...leaving({}).open, balance: "4250000000" },
      }),
    },
  },
};

const SIZES = { computer: { width: 1280, height: 860 }, mobile: { width: 390, height: 844 } };

for (const [name, state] of Object.entries(STATES)) {
  for (const [size, viewport] of Object.entries(SIZES)) {
    for (const colorScheme of ["light", "dark"] as const) {
      test(`${name}, ${size}, ${colorScheme}`, async ({ page, context }) => {
        await page.setViewportSize(viewport);
        await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
        await signIn(context, { id: ME, email: "alice@example.com" });
        await page.route("**/api/**", async (route) => {
          const { pathname } = new URL(route.request().url());
          if (pathname === "/api/customer/workspaces/init") {
            return route.fulfill({
              json: { person: ME, workspace_id: OWN, workspaces: [{ id: OWN, name: "alice", own: true }, { id: THEIRS, name: "Garden" }] },
            });
          }
          if (pathname in state.answers) return route.fulfill({ json: state.answers[pathname] });
          if (pathname.startsWith("/api/v1/")) return route.fulfill({ status: 503, json: { code: "unavailable" } });
          return route.continue();
        });
        await page.goto(state.path, { waitUntil: "domcontentloaded" });
        await expect(page.getByRole("heading", { level: 1, name: state.says })).toBeVisible();
        await expect(page.locator("html")).toHaveClass(colorScheme === "dark" ? /\bdark\b/ : /^(?!.*\bdark\b)/);
        await state.then?.(page);

        const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(wide, "wider than the screen").toBeLessThanOrEqual(0);
        const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
        expect(violations.filter((v) => v.impact === "serious" || v.impact === "critical").map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(" ")}`)).toEqual([]);
        if (process.env.PICTURES) {
          await page.screenshot({ path: `${process.env.PICTURES}/${name}-${size}-${colorScheme}.jpg`, type: "jpeg", quality: 60, fullPage: !(await page.getByRole("dialog").isVisible()) });
        }
      });
    }
  }
}
