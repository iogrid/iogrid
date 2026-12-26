import type { NextRequest } from "next/server";

import { handlers } from "@/lib/auth";
import { LINK_PATH, linkPage, mayUseLink } from "@/lib/open-link";
import { withStatus } from "@/lib/sign-in-mail";

/**
 * Asking for the session does not renew it either, see `src/middleware.ts`:
 * the answer may arrive after the one to a sign-out. And a sign-in link that is
 * only looked at is not used up: that takes the button on its page.
 */
const reading =
  (handler: (request: NextRequest) => Promise<Response>) =>
  async (request: NextRequest) => {
    const { pathname } = request.nextUrl;
    if (pathname === LINK_PATH && !mayUseLink(request)) return linkPage(request.nextUrl);
    const answer = withStatus(await handler(request));
    if (pathname === "/api/auth/session") {
      answer.headers.delete("set-cookie");
    }
    return answer;
  };

export const GET = reading(handlers.GET);
export const POST = reading(handlers.POST);
