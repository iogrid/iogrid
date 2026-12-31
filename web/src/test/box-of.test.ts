/** Which box a computer has: from its model, and where that is not known, from the names that people and their systems give. */
import { expect, it } from "vitest";

import { boxNamed } from "@/design/device";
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

const NAMES = ["Kitchen", "Mac mini", "MacBook of Sam", "Office-iMac", "Mac Studio"];

it.each([
  ["Mac16,10", "mini"],
  ["Macmini9,1", "mini"],
  ["Mac13,1", "studio"],
  ["Mac15,14", "studio"],
  ["Mac16,3", "imac"],
  ["iMac21,1", "imac"],
  ["iMacPro1,1", "imac"],
  ["Mac14,8", "tower"],
  ["MacPro7,1", "tower"],
  ["Mac16,1", "laptop"],
  ["Mac14,2", "laptop"],
  ["MacBookPro16,1", "laptop"],
  ["MacBookAir10,1", "laptop"],
])("a Mac of the model %s is a %s, whatever its name is", (model, box) => {
  for (const name of NAMES) expect(boxNamed("mac", name, model), name).toBe(box);
});

it.each([
  ["laptop", "laptop"],
  ["desktop", "tower"],
  ["server", "server"],
])("another computer that says %s is a %s, whatever its name is", (model, box) => {
  for (const os of ["win", "linux"] as const) for (const name of [...NAMES, "LAPTOP-7Q2F"]) expect(boxNamed(os, name, model), name).toBe(box);
});

it.each([undefined, "", "Mac99,1", "VirtualMac2,1", "laptop", "mini", " Mac16,10", "constructor", "__proto__", "<b>"])("a Mac that says %s is drawn by its name, as before", (model) => {
  expect(boxNamed("mac", "Office-iMac", model)).toBe("imac");
  expect(boxNamed("mac", "Kitchen", model)).toBeUndefined();
});

it.each([undefined, "", "Mac16,10", "MacBookPro16,1", "tower", "constructor", "toString"])("so is another computer that says %s", (model) => {
  expect(boxNamed("win", "LAPTOP-7Q2F", model)).toBe("laptop");
  expect(boxNamed("linux", "Kitchen", model)).toBeUndefined();
});
