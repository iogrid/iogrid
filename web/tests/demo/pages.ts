/** What every visitor of a demo does: he opens the phone, and uses its one menu. */
import { expect, type Page } from "@playwright/test";

export const starts = (page: Page) => page.getByRole("button", { name: "Open", exact: true });

/** The phone has a window of its own on a computer. On a phone it is in the same page. */
export async function openPhone(page: Page, open = starts(page)): Promise<Page> {
  await expect(open).toBeEnabled();
  if (await page.evaluate(() => matchMedia("(pointer: coarse)").matches)) {
    await open.click();
    return page;
  }
  const [phone] = await Promise.all([page.waitForEvent("popup"), open.click()]);
  // The window is there before its page is: until then it has nothing to measure.
  await phone.waitForURL(/^https?:/);
  return phone;
}

/** All else lies behind this one button. On a computer, and below a picture that leaves room for a line, it is called "More". */
export const dot = (phone: Page) => phone.getByRole("button", { name: /^(Menu|More)$/ }).filter({ visible: true });

/** What stands above the phone or beside it, on a computer. */
export const above = (phone: Page) => phone.locator("[data-out]");

/** Does what a sign says, wherever that is: above the phone, in the menu, or there behind "More". */
export async function press(phone: Page, name: string): Promise<void> {
  const there = above(phone).getByRole("button", { name, exact: true });
  if (await there.isVisible()) return there.click();
  await dot(phone).click();
  const menu = phone.getByRole("dialog");
  const sign = menu.getByRole("button", { name, exact: true });
  if (!(await sign.isVisible())) await menu.getByRole("button", { name: "More", exact: true }).click();
  await sign.click();
}

/** Where the body of the phone, its picture and the bar are, and how large the page is. */
export const places = (phone: Page) =>
  phone.evaluate(() => {
    const at = (what: string) => {
      const { x, y, width, height } = document.querySelector(what)?.getBoundingClientRect() ?? new DOMRect();
      return { x, y, width, height };
    };
    const { scrollWidth, scrollHeight } = document.documentElement;
    return { page: { width: innerWidth, height: innerHeight }, body: at(".op-body"), picture: at("[role=application]"), bar: at(".op-bar"), scrolls: scrollWidth > innerWidth || scrollHeight > innerHeight };
  });

export async function ends(phone: Page): Promise<void> {
  await press(phone, "End the demo");
  await phone.getByRole("button", { name: "End it" }).click();
}
