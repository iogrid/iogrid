import type { NextRequest } from "next/server";

import { handlers } from "@/lib/auth";
import { withStatus } from "@/lib/sign-in-mail";

/**
 * Asking for the session does not renew it either, see `src/middleware.ts`:
 * the answer may arrive after the one to a sign-out.
 */
const reading =
  (handler: (request: NextRequest) => Promise<Response>) =>
  async (request: NextRequest) => {
    const answer = withStatus(await handler(request));
    if (request.nextUrl.pathname === "/api/auth/session") {
      answer.headers.delete("set-cookie");
    }
    return answer;
  };

export const GET = reading(handlers.GET);
export const POST = reading(handlers.POST);
