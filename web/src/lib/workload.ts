import { readFile } from "node:fs/promises";
import path from "node:path";

/**
 * Shows a service of the coordinator which one of ours calls it: the token that
 * Kubernetes signs for this pod, for one receiver and ten minutes
 * (docs/adr/0004-paying-for-builds.md, section 8). The receiver counts it and
 * refuses nobody. web/ and admin/ have the same copy; for the services it is
 * coordinator/shared/workload.
 *
 * The file is read for every call, because Kubernetes replaces it. Without a good
 * one the call goes without the header. For the server alone: the token is in no
 * answer to a browser, and `node:fs` keeps this file out of what a browser loads.
 */
export async function workloadHeader(
  receiver: "gateway-bff" | "identity-svc",
): Promise<Record<string, string>> {
  const dir =
    process.env.IOGRID_WORKLOAD_DIR || "/var/run/secrets/iogrid-workload";
  let why = "it holds no token";
  try {
    const token = (await readFile(path.join(dir, receiver), "utf8")).trim();
    // fetch() refuses other characters with an error that repeats them.
    if (/^[\w.-]{1,8192}$/.test(token)) return { "x-iogrid-workload": token };
  } catch (err) {
    why = (err as NodeJS.ErrnoException).code ?? "it cannot be read";
  }
  if (!(Date.now() - (told.get(receiver) ?? -Infinity) < HOUR)) {
    told.set(receiver, Date.now());
    console.warn(
      `this website cannot show ${receiver} who it is, its calls go on without: ${path.join(dir, receiver)}: ${why}`,
    );
  }
  return {};
}

const HOUR = 3_600_000;
const told = new Map<string, number>();
