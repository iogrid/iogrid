import type { ComputerLook } from "@/design";

/** What a computer that is not connected yet can be, and where its way begins. Only a Mac has work today. */
export const KINDS: { look: ComputerLook; name: string; says: string; earns?: boolean; width: number; href: string }[] = [
  { look: "tower", name: "Windows", says: "work is coming", width: 60, href: "/macs/new/get?system=win" },
  { look: "linux", name: "Linux", says: "work is coming", width: 88, href: "/macs/new/get?system=linux" },
  { look: "mini", name: "Mac", says: "earns today", earns: true, width: 100, href: "/macs/new" },
];
