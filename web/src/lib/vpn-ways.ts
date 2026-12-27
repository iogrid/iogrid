import { clock } from "@/lib/phones";
import type { VpnDevice, VpnHome } from "@/lib/vpn";

/**
 * How it stands with the way of a device. What takes the internet from it comes first, and of that what lasts
 * longest: nobody wakes a computer for a phone that has no internet before midnight all the same.
 */
export type Way = "gone" | "not-offered" | "used-up" | "asleep" | "shut" | "now" | "can";

/** Longer than a phone is silent while somebody reads on it. */
const USED_NOW_MS = 5 * 60_000;

type Known = Pick<VpnHome, "computers" | "gb_a_day">;
const itsComputer = (d: VpnDevice, { computers }: Known) => computers?.find((c) => c.id === d.computer);

export function wayOf(d: VpnDevice, vpn: Known): Way {
  const its = itsComputer(d, vpn);
  if (!its) return "gone";
  if (!its.offered) return "not-offered";
  if (vpn.gb_a_day && d.today >= vpn.gb_a_day * 1e9) return "used-up";
  if (!its.yes) return its.there ? "shut" : "asleep";
  return d.used_at && Date.now() - Date.parse(d.used_at) < USED_NOW_MS ? "now" : "can";
}

/** The device of which the page speaks: one that has used up its day, and else the one that was used last. */
export function mainDevice(devices: VpnDevice[], vpn: Known): VpnDevice | undefined {
  const spent = (d: VpnDevice) => Number(wayOf(d, vpn) === "used-up");
  const last = (d: VpnDevice) => Date.parse(d.used_at ?? d.made_at);
  return [...devices].sort((a, b) => spent(b) - spent(a) || last(b) - last(a))[0];
}

const DAY_MS = 86_400_000;
/** When the gigabytes of a day begin anew: at midnight UTC, in the hours of whoever reads it. */
export const newDay = () => clock(new Date((Math.floor(Date.now() / DAY_MS) + 1) * DAY_MS).toISOString());

/** The way out for a device that has no internet. */
export const TAKE_AWAY = "take the settings away on it: Settings, General, “VPN & Device Management”";

/** What the page says of a device: the headline, the line under it, and `none`, why it has no internet now. */
export function wordsOf(d: VpnDevice, vpn: Known): { title: string; lead?: string; none?: string } {
  const home = itsComputer(d, vpn)?.name ?? d.computer_name;
  const until = (it: string) => `${d.name} has no internet until ${it}, or until you ${TAKE_AWAY}.`;
  switch (wayOf(d, vpn)) {
    case "gone":
      return { title: `${home} is not in your account any more.`, lead: `${d.name} has no internet until you ${TAKE_AWAY}.`, none: "its computer is not in your account any more" };
    case "not-offered":
      return { title: `We do not offer the VPN where ${home} is.`, lead: `${d.name} has no internet until you ${TAKE_AWAY}.`, none: `we do not offer the VPN where ${home} is` };
    case "used-up":
      return { title: `${d.name} has used its ${vpn.gb_a_day} GB of today.`, lead: `It has no internet until ${newDay()}, or until you ${TAKE_AWAY}.`, none: `its ${vpn.gb_a_day} GB begin anew at ${newDay()}` };
    case "asleep":
      return { title: `${home} is asleep.`, lead: `Wake it, or look whether it is on and online. ${until("then")}`, none: `${home} is asleep` };
    case "shut":
      return { title: `${home} lets nobody out right now.`, lead: `If it is paused, let it go on. If not, say yes at it again. ${until("then")}`, none: `${home} lets nobody out right now` };
    case "now":
      return { title: `${d.name} goes through ${home}.` };
    case "can":
      return { title: `${d.name} can go through ${home}.` };
  }
}
