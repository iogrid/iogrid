import { cookies } from "next/headers";

import { auth } from "@/lib/auth";

/** Whether this browser has the cookie of a session. That may have ended. */
const hasSession = async () => (await cookies()).getAll().some(({ name }) => /^(__Secure-)?authjs\.session-token/.test(name));

/** Who is signed in, on a page that is for everybody. Only `auth()` knows, and it costs a question: for a stranger there is none. */
export const whoIsHere = async () => ((await hasSession()) ? (await auth())?.user : undefined);
