import AxeBuilder from "@axe-core/playwright";
import { expect, type Page, test } from "@playwright/test";

import { signIn } from "../session";

/**
 * /connect/app: a program asks for a key and a person answers (docs/adr/0023), at a computer and at a mobile,
 * by day and by night: no finding of axe that is serious or critical, and nothing wider than the screen. The
 * website is real, with its policy for scripts; its services are made up here.
 *
 * PICTURES=<folder> also keeps a picture of each.
 */

const ME = "00000000-0000-4000-8000-0000000000aa";
const OWN = "11111111-1111-4111-8111-111111111111";
const TEAM = "22222222-2222-4222-8222-222222222222";
const CODE = "WDJB-MJHT";
const ASK = { name: "Agenity", scope: "ai", code: CODE, until: "2030-01-02T03:04:05Z" };

interface State {
  path: string;
  teams?: boolean;
  look?: { status: number; json: object };
  then: (page: Page) => Promise<void>;
}
const title = (page: Page, name: string) => expect(page.getByRole("heading", { level: 1, name })).toBeVisible();

const STATES: Record<string, State> = {
  question: {
    path: `/connect/app?code=${CODE}`,
    then: async (page) => {
      await title(page, "Connect “Agenity”?");
      await expect(page.getByTestId("its-code")).toHaveText(CODE);
      await expect(page.getByRole("button", { name: "Yes, connect it" }), "as he sees it after a second").toBeEnabled();
    },
  },
  programs: {
    path: `/connect/app?code=${CODE}`,
    look: { status: 200, json: { ...ASK, scope: "programs", grid_a_day: "500" } },
    then: async (page) => {
      await expect(page.getByText(/goes on and costs until it is stopped/)).toBeVisible();
      await expect(page.getByRole("button", { name: "Yes, connect it" })).toBeEnabled();
    },
  },
  teams: { path: `/connect/app?code=${CODE}`, teams: true, then: (page) => expect(page.getByRole("radio", { name: "Garden" })).toBeVisible() },
  yes: {
    path: "/connect/app",
    then: async (page) => {
      await title(page, "Connect a program");
      await page.getByLabel("The code").fill("wdjb mjht");
      await page.getByLabel("The code").press("Enter");
      await page.getByRole("button", { name: "Yes, connect it" }).click();
      await title(page, "Connected.");
    },
  },
  late: {
    path: `/connect/app?code=${CODE}`,
    look: { status: 404, json: { code: "code_unknown", message: "nobody waits with this code" } },
    then: (page) => expect(page.getByText(/^Nobody waits with this code/)).toBeVisible(),
  },
};

const SIZES = { computer: { width: 1280, height: 860 }, mobile: { width: 390, height: 844 } };

for (const [name, state] of Object.entries(STATES)) {
  for (const [size, viewport] of Object.entries(SIZES)) {
    for (const colorScheme of ["light", "dark"] as const) {
      test(`connect a program, ${name}, ${size}, ${colorScheme}`, async ({ page, context }) => {
        await page.setViewportSize(viewport);
        await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
        await signIn(context, { id: ME, email: "alice@example.com" });
        const broken: string[] = [];
        page.on("console", (m) => /Content Security Policy|Hydration/i.test(m.text()) && broken.push(m.text()));
        await page.route("**/api/customer/workspaces/init", (route) =>
          route.fulfill({
            json: { person: ME, workspace_id: OWN, workspaces: [{ id: OWN, name: "alice", own: true }, ...(state.teams ? [{ id: TEAM, name: "Garden" }] : [])] },
          }),
        );
        await page.route("**/api/v1/customer/connect/look", (route) => route.fulfill(state.look ?? { json: ASK }));
        await page.route("**/api/v1/customer/connect", (route) => {
          expect(route.request().postDataJSON()).toEqual({ code: CODE, yes: true, workspace_id: OWN });
          return route.fulfill({ status: 204 });
        });
        await page.goto(state.path);
        await state.then(page);

        const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
        expect(violations.filter((v) => v.impact === "serious" || v.impact === "critical").map((v) => `${v.id}: ${v.nodes.map((n) => n.html).join(" ")}`)).toEqual([]);
        expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
        expect(broken).toEqual([]);
        if (process.env.PICTURES) await page.screenshot({ path: `${process.env.PICTURES}/connect-${name}-${size}-${colorScheme}.png`, fullPage: true });
      });
    }
  }
}

test("whoever is not signed in goes to the door, and comes back with the code", async ({ page }) => {
  await page.goto(`/connect/app?code=${CODE}`);
  await expect(page).toHaveURL(new RegExp(`/in\\?to=%2Fconnect%2Fapp%3Fcode%3D${CODE}$`));
  await expect(page.getByText("Then you see what the program asks for.")).toBeVisible();
});
