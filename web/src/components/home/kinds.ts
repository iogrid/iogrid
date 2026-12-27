import type { SystemId } from "@/lib/pairing";

/** What a computer that is not connected yet can be, and where its way begins. Only a Mac has work today. */
export const KINDS: { system: SystemId; name: string; says: string; earns?: boolean; href: string }[] = [
  { system: "win", name: "Windows", says: "work is coming", href: "/macs/new/get?system=win" },
  { system: "linux", name: "Linux", says: "work is coming", href: "/macs/new/get?system=linux" },
  { system: "mac", name: "Mac", says: "earns today", earns: true, href: "/macs/new/mac" },
];
