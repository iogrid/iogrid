import { ApiError } from "@/lib/api";
import { why } from "@/lib/phones";

/** What the page of a build needs for the way to TestFlight in the customer's own Apple account (docs/adr/0031-to-the-customers-own-testflight.md). */

export interface AppleKey {
  key_id: string;
  kind: "team" | "individual";
  set_at: string;
}

export interface Upload {
  file: string;
  /** `ready` only once Apple says so. */
  state: "uploading" | "checking" | "question" | "ready" | "failed";
  /** For a person to read, with Apple's own words where Apple gives a reason. */
  message: string;
  bytes: number;
  bytes_sent: number;
}

const of = (workspace: string) => `?${new URLSearchParams({ workspace_id: workspace })}`;
export const uploadsAt = (workspace: string, id: string) => `/api/v1/customer/builds/${id}/testflight${of(workspace)}`;
export const KEY_PLACE = "/api/v1/customer/apple-key";
export const appleKeyAt = (workspace: string) => `${KEY_PLACE}${of(workspace)}`;

/** What is wrong with a part of a key, by its name at the service. */
export const wrongPart = {
  key_id: "This is not a key ID. It has ten letters and digits, and stands beside the key and in the name of its file.",
  issuer_id: "This is not an issuer ID. It stands above the team keys, and looks like 57246542-96fe-1a63-e053-0824d011072a.",
  private_key: "This is not the file from Apple. Its name ends in .p8.",
};

/** For these the service says in plain words what is so, often with Apple's own reason (package testflight of build-gateway). */
const IN_ITS_WORDS = new Set([
  "no_apple_key",
  "apple_refuses_key",
  "apple_key_changed",
  "build_not_finished",
  "no_app",
  "several_apps",
  "not_for_testflight",
  "not_from_trusted_mac",
  "too_many_uploads",
  "apple_away",
]);

export function whyNotToApple(e: unknown): string {
  if (e instanceof ApiError) {
    if (IN_ITS_WORDS.has(e.code)) return e.message;
    if (e.code === "too_many_requests") return "Too many keys in a short time. Try again in a minute.";
    if (e.code === "no_testflight") return "ioGrid cannot send apps to TestFlight right now. Try again later.";
  }
  return why(e);
}
