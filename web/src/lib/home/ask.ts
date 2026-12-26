import { NextRequest } from "next/server";

import { ApiError } from "@/lib/api";
import { proxyToBff } from "@/lib/bff-proxy";
import type { Ask } from "./answer";

/** Asks for a call of this website as whoever has sent `req`, without a way through the network to itself. */
export const askAs =
  (req: NextRequest): Ask =>
  async <T>(path: string) => {
    const answer = await proxyToBff(new NextRequest(new URL(path, req.url), { headers: { accept: "application/json" } }));
    if (!answer.ok) throw new ApiError(answer.status, "refused", path);
    return (await answer.json()) as T;
  };
