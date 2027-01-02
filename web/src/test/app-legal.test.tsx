/** The licence of the iPhone app and the two pages about privacy: what one says of the sign-in and of the places, the others say too. */
import type { ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";

import Licence from "@/app/legal/mobile-eula/page";
import AppPrivacy from "@/app/legal/mobile-privacy/page";
import Privacy from "@/app/privacy/page";
import { exitsAre } from "@/content/products";

vi.mock("next/font/local", () => ({ default: () => ({ variable: "" }) }));
vi.mock("next/headers", () => ({ cookies: async () => ({ getAll: () => [] }), headers: async () => new Headers() }));
vi.mock("@/lib/auth", () => ({ auth: async () => null }));
// The frame around the words has a test of its own.
vi.mock("@/outside/frame", () => ({
  Outside: ({ children }: { children: ReactElement }) => children,
  Words: ({ children }: { children: ReactElement }) => children,
}));

const text = (page: ReactElement) => {
  const main = document.createElement("main");
  main.innerHTML = renderToStaticMarkup(page);
  return main.textContent!.replace(/\s+/g, " ");
};
const pages = { licence: text(<Licence />), "privacy of the app": text(<AppPrivacy />), privacy: text(<Privacy />) };

it.each(Object.entries(pages))("%s: the places are ours today, in the same sentence", (_, words) => {
  expect(words).toContain(exitsAre(false));
  expect(words).not.toMatch(/somebody in the ioGrid network|residential VPN/i);
});

it("the VPN installs new versions by itself, and who sees that it asks", () => {
  expect(pages.privacy).toContain("the VPN for a Mac asks there every few hours for a new one, also while it is off, the VPN in a container once a day, and ioGrid on Linux and Windows fetches its versions there.");
  expect(pages.privacy).toContain("The VPN on a computer also asks Apple, outside the tunnel, whether the network wants a sign-in first");
  expect(pages.privacy).toContain("GitHub sees the address of your own connection then, except from a Mac whose VPN is on");
});

it("the licence and the privacy of the app: no sign-in for the VPN, and a code by mail for the balance", () => {
  for (const words of [pages.licence, pages["privacy of the app"]]) {
    expect(words).toMatch(/you sign in with your mail address and (a code|six digits) that we send there/i);
    expect(words).not.toMatch(/GB a month are free|no mail address|16 digits, and they are your account/);
    expect(words).not.toMatch(/Sign in with Apple|Apple ID/);
  }
});
