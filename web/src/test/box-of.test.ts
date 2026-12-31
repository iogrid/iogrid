/** Which box a computer has, from the names that people and their systems give. */
import { expect, it } from "vitest";

import type { HomeMac } from "@/lib/home/answer";
import { boxOf } from "@/lib/home/macs";

const of = (mac: boolean, name: string, technical?: string) => boxOf({ mac, name, about: { technical } } as HomeMac);

it.each([
  ["Annas-MacBook-Air", "laptop"],
  ["MacBook Pro of Sam", "laptop"],
  ["Mac mini", "mini"],
  ["Office-iMac", "imac"],
  ["Mac-Studio-2", "studio"],
  ["Studio Mac", "studio"],
  ["Macmini.local", "mini"],
])("a Mac named %s is a %s", (name, box) => expect(of(true, name)).toBe(box));

it("knows it by the name of its network when its owner calls it otherwise", () => expect(of(true, "Kitchen", "Sams-Mac-mini")).toBe("mini"));

it("a Windows laptop says so by its name, and other systems never look like a Mac", () => {
  expect(of(false, "LAPTOP-7Q2F")).toBe("laptop");
  expect(of(false, "DESKTOP-1A2B")).toBeUndefined();
  expect(of(false, "mini-server")).toBeUndefined();
});

it("says nothing where the names say nothing", () => expect(of(true, "Kitchen")).toBeUndefined());
