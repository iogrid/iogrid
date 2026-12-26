import { createPrivateKey, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";

import { googleSignInEnabled } from "@/lib/google-oauth";

/**
 * What this installation has from Google and from Apple for "Continue with ...". It lies in
 * two Secrets that the pod sees as files of one folder, and that may come later or never
 * (docs/RUNBOOKS.md §5, "Sign-in with Google and Apple"). The files are read at each use, so
 * a button is there as soon as its files are, without a restart, and gone with them. For the
 * server only.
 */
function stored(file: string): string {
  const dir = process.env.IOGRID_SIGN_IN_DIR || "/var/run/secrets/iogrid-sign-in";
  try {
    return readFileSync(path.join(dir, file), "utf8").trim();
  } catch {
    return "";
  }
}

/** The client of Google, or none while a part of it is missing or a placeholder. */
export function googleKeys() {
  const files = { clientId: stored("google-client-id"), clientSecret: stored("google-client-secret") };
  const { clientId = "", clientSecret = "" } =
    files.clientId && files.clientSecret
      ? files
      : { clientId: process.env.GOOGLE_CLIENT_ID, clientSecret: process.env.GOOGLE_CLIENT_SECRET };
  return googleSignInEnabled(clientId) && googleSignInEnabled(clientSecret)
    ? { clientId, clientSecret }
    : undefined;
}

export interface AppleKeys {
  /** The Services ID. */
  clientId: string;
  teamId: string;
  keyId: string;
  /** What Apple gives out once, as AuthKey_<key id>.p8. */
  key: KeyObject;
}

/** The client of Apple, or none while a part of it is missing or the key is no such key. */
export function appleKeys(): AppleKeys | undefined {
  const clientId = stored("apple-services-id");
  const teamId = stored("apple-team-id");
  const keyId = stored("apple-key-id");
  const pem = stored("apple-key.p8");
  if (!clientId || !teamId || !keyId || !pem) return undefined;
  try {
    const key = createPrivateKey(pem);
    return key.asymmetricKeyDetails?.namedCurve === "prime256v1" ? { clientId, teamId, keyId, key } : undefined;
  } catch {
    return undefined;
  }
}
