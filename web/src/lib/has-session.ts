import { cookies } from "next/headers";

/** Whether this browser has the cookie of a session. That may have ended: only `auth()` knows, and it costs a question. */
export const hasSession = async () => (await cookies()).getAll().some(({ name }) => /^(__Secure-)?authjs\.session-token/.test(name));
