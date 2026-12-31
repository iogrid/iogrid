import type { SystemId } from "@/lib/pairing";
import { SERVICES } from "@/lib/services";

/** Whether there is a service today whose work such a computer can do. */
const earns = (system: SystemId) => SERVICES.some((s) => s.shares && s.on.includes(system));
const kind = (system: SystemId, name: string, href: string) => ({
  system,
  name,
  says: earns(system) ? "earns today" : "work is coming",
  earns: earns(system),
  href,
});

/** What a computer that is not connected yet can be, and where its way begins. */
export const KINDS = [
  kind("win", "Windows", "/macs/new/get?system=win"),
  kind("linux", "Linux", "/macs/new/get?system=linux"),
  kind("mac", "Mac", "/macs/new/mac"),
];
