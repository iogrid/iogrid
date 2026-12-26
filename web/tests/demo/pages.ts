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

/** Nothing but the app is on the screen: all else lies behind this one button. */
export const dot = (phone: Page) => phone.getByRole("button", { name: "Menu", exact: true });

/** The lines of the open menu. */
export const lines = (phone: Page) => phone.getByRole("dialog").locator("button[aria-describedby]").filter({ visible: true });

/** Chooses something in the menu, also from the part that is folded away. */
export async function press(phone: Page, name: string): Promise<void> {
  await dot(phone).click();
  const menu = phone.getByRole("dialog");
  const line = menu.getByRole("button", { name, exact: true });
  if (!(await line.isVisible())) await menu.locator("summary").click();
  await line.click();
}

export async function ends(phone: Page): Promise<void> {
  await press(phone, "End the demo");
  await phone.getByRole("button", { name: "End it" }).click();
}
