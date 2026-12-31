import { whichCan } from "@/lib/demo/words";
import { inMinutes, KIND, when } from "@/lib/phones";
import type { Platform } from "@/lib/platform";

/** The builds that the tools of a workspace have ordered, as its members see them (docs/contracts/builds-v1). */

export interface Ordered {
  id: string;
  platform: Platform;
  /** The name of the repository. Not there for code that a tool has sent. */
  name?: string;
  git_ref?: string;
  status: string;
  /** 1 for the build that is next. */
  queue_position?: number;
  /** While it waits: no computer that is connected can run it. */
  none_can?: boolean;
  /** What kind of computer could: "a Mac with macOS 26 or newer". */
  could_run?: string;
  /** Why it did not work. */
  failure?: string;
  submitted_at: string;
  started_at?: string;
  finished_at?: string;
  /** The names of what it has made and what is still here. */
  results: string[];
  expires_at?: string;
}

/** A film or a picture that a build has brought back, mostly of its tests. */
export interface Shown {
  name: string;
  type: "video/mp4" | "image/png";
  size_bytes: number;
}

/** One of them, as its own page shows it. */
export interface OneOrdered extends Ordered {
  shown: Shown[];
  shown_until?: string;
}

/** Nothing happens to it any more. */
export const isOver = (b: Ordered) => ["succeeded", "failed", "cancelled", "timed_out", "rejected"].includes(b.status);

const of = (workspace: string) => `?${new URLSearchParams({ workspace_id: workspace })}`;
export const buildAt = (workspace: string, id: string) => `/api/v1/customer/builds/${id}${of(workspace)}`;
export const shownAt = (workspace: string, id: string, name: string) => `/api/v1/customer/builds/${id}/shown/${encodeURIComponent(name)}${of(workspace)}`;
export const buildsAt = (workspace: string) => `/api/v1/customer/builds?${new URLSearchParams({ workspace_id: workspace })}`;

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });

const WAITS: Record<string, string> = {
  awaiting_credit: "We look whether your GRID are enough.",
  awaiting_source: "It waits for its code.",
  dispatched: "It goes to a Mac.",
};

const FAILED: Record<string, string> = {
  command: "its own command ended with a mistake. Your tool has the log.",
  time_limit: "it took longer than it may.",
  source: "its code did not come, or could not be opened.",
  machine: "that was the Mac or us, not your app. Order it once more.",
  results: "it was built, but the files did not come back. Order it once more.",
  refused: "it cannot be built as it was ordered. Your tool says why.",
};

/** "notes for iPhone" */
export const titleOf = (b: Ordered) => `${b.name || b.results[0]?.replace(/\.[a-z]+(\.zip)?$/i, "") || "An app"} for ${KIND[b.platform]}`;

/** What became of it, in one or two sentences. */
export function became(b: Ordered): string {
  switch (b.status) {
    case "queued": {
      if (b.none_can) {
        const which = whichCan(b);
        return `No connected ${b.platform === "android" ? "computer" : "Mac"} can build it right now.${which ? ` ${which}.` : ""} It begins by itself when one is there, and costs nothing until then.`;
      }
      const before = (b.queue_position ?? 1) - 1;
      return before > 0 ? `It waits for a Mac, ${before === 1 ? "one build is" : `${before} builds are`} before it.` : "It waits for a Mac.";
    }
    case "running":
      return b.started_at ? `It is being built, since ${when(b.started_at).replace(/^(at|on) /, "")}.` : "It is being built.";
    case "succeeded":
      if (b.results.length === 0) return "Done. No file of it is here any more.";
      return `Done. ${b.results.length === 1 ? "Its file stays" : `Its ${b.results.length} files stay`} here${b.expires_at ? ` until ${day(b.expires_at)}` : ""}.`;
    case "cancelled":
      return "It was stopped.";
    case "failed":
    case "timed_out":
    case "rejected":
      return `It did not work: ${FAILED[b.failure ?? ""] ?? "your tool says why."}`;
    default:
      return WAITS[b.status] ?? "It is on its way.";
  }
}

/** When it was ordered, from what, and how long it took. */
export function ordered(b: Ordered): string {
  const took = b.started_at && b.finished_at ? Math.max(1, Math.ceil((Date.parse(b.finished_at) - Date.parse(b.started_at)) / 60_000)) : 0;
  return [`Ordered ${when(b.submitted_at)}`, b.name && b.git_ref ? `from ${b.git_ref}` : "", took ? `took ${inMinutes(took)}` : ""].filter(Boolean).join(", ") + ".";
}
