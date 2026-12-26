import type { BrowserContext } from "@playwright/test";

import { ApiError } from "../src/lib/api";
import { type Ask, homeOf } from "../src/lib/home/answer";

/**
 * /api/home is put together at the server of the website from calls that are there. A test that makes up
 * those calls in the browser gets the same answer here, from the same function.
 */
export async function answersHome(context: BrowserContext, site: string) {
  await context.route(`${site}/api/home?*`, async (route) => {
    const asked = new URL(route.request().url()).searchParams;
    const frame = route.request().frame();
    const ask: Ask = async <T>(path: string) => {
      const { status, body } = await frame.evaluate(async (at) => {
        const answer = await fetch(at);
        return { status: answer.status, body: await answer.json().catch(() => null) };
      }, path);
      if (status !== 200) throw new ApiError(status, "refused", path);
      return body as T;
    };
    const home = await homeOf(ask, asked.get("workspace_id") ?? "", asked.get("person") ?? undefined);
    // The page has gone on meanwhile.
    await route.fulfill({ json: home }).catch(() => {});
  });
}
