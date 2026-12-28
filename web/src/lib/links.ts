import { short } from "@/design/amount";
import { browserApi } from "@/lib/api";
import { inMinutes, when, type Sent } from "@/lib/phones";
import { ON, type PhoneSize } from "@/lib/phone-size";
import type { Platform } from "@/lib/platform";

/** The links that show an app of a workspace to others (docs/adr/0006-demo-in-the-browser.md). */

export interface ShownLink extends Sent {
  id: string;
  app: string;
  platform: Platform;
  /** Of the phones that it opens. Not there where there is no choice. */
  size?: PhoneSize;
  created_at: string;
  /** What its maker has allowed. Not there: as much as they like. */
  expires_at?: string;
  starts_left?: number;
  max_minutes?: number;
  /** Why it opens nothing any more. */
  over?: string;
  /** So often it was opened, and what that cost so far. */
  visits: number;
  minutes: number;
  amount: string;
  /** Somebody has it open. Without `since` it still starts. */
  open?: { id: string; since?: string };
}

export interface ShownLinks {
  links: ShownLink[];
  /** What is longer ago is in no number. */
  counted_days: number;
}

/** What its maker allows. What he leaves out has no end. */
export interface Allows {
  starts?: number;
  max_minutes?: number;
  expires_at?: string;
}

const PLACE = "/api/v1/customer/links";
const of = (workspace: string, rest = "") => `${PLACE}${rest}?${new URLSearchParams({ workspace_id: workspace })}`;

export const linksAt = (workspace: string) => of(workspace);
export const listLinks = (workspace: string) => browserApi().get<ShownLinks>(of(workspace));
/** The one answer with the address: nobody can say it a second time. */
export const makeLink = (workspace: string, { build_id, artifact }: Sent, allows: Allows & { size?: PhoneSize }) =>
  browserApi().post<{ id: string; url: string; app: string }>(PLACE, { workspace_id: workspace, build_id, artifact, ...allows });
/** It opens nothing any more, and whoever has it open is out. */
export const endLink = (workspace: string, id: string) => browserApi().del<void>(of(workspace, `/${id}`));
/** Only whoever has it open now is out. */
export const endVisit = (workspace: string, id: string, visit: string) => browserApi().del<void>(of(workspace, `/${id}/visits/${visit}`));

/** The page that makes a link to this app. */
export const showOf = (workspace: string, { build_id, artifact }: Sent) => `/show/${build_id}?${new URLSearchParams({ file: artifact, workspace })}` as const;

// ---- words ----------------------------------------------------------------

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });

const OVER: Record<string, string> = {
  link_expired: "Its last day is over.",
  link_used_up: "It was opened as often as you allowed.",
  app_does_not_start: "The app did not start three times in a row, so the link has ended.",
};

/** "Shop, opened 3 times". What is longer ago than `days` nobody has counted. */
export function opened({ app, visits, created_at }: ShownLink, days: number, now = Date.now()): string {
  const all = now - Date.parse(created_at) < days * 24 * 60 * 60_000;
  if (visits === 0) return `${app}, not opened ${all ? "yet" : `in the last ${days} days`}`;
  return `${app}, opened ${visits === 1 ? "once" : `${visits} times`}${all ? "" : ` in the last ${days} days`}`;
}

/** What it cost, who has it open, until when it works, and which one it is: two links to one app have the same name. */
export function standing(l: ShownLink): string {
  const cost = l.visits === 0 ? "" : BigInt(l.amount) > 0n ? `${inMinutes(l.minutes)}, ${short(BigInt(l.amount))} GRID.` : "It has cost you nothing.";
  const open = !l.open ? "" : l.open.since ? `Somebody opened it ${when(l.open.since)} and has it open now.` : "It opens for somebody right now.";
  const rule = l.over
    ? (OVER[l.over] ?? "It opens nothing any more.")
    : [
        l.expires_at ? `The link works until ${day(l.expires_at)}.` : l.starts_left === undefined ? "The link works until you end it." : "",
        l.starts_left === undefined ? "" : `It can be opened ${l.starts_left === 1 ? "once more" : `${l.starts_left} more times`}.`,
        l.max_minutes ? `At most ${inMinutes(l.max_minutes)} each time.` : "",
      ]
        .filter(Boolean)
        .join(" ");
  const size = !l.size || l.size === "normal" ? "" : `It opens on ${ON[l.platform][l.size]}.`;
  return [cost, open, rule, size, `Made ${when(l.created_at)}.`].filter(Boolean).join(" ");
}
