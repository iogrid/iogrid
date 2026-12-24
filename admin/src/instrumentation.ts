// Next.js calls this once when the server starts, before the first request.
export async function register() {
  if (process.env.NEXT_RUNTIME === "nodejs") {
    const { queryClient } = await import("@/db/client");
    const { prepareSignInTables } = await import("@/db/sign-in-tables");
    if (queryClient) await prepareSignInTables(queryClient);
    else console.error("nobody can sign in, and /readyz stays at 503: neither DATABASE_URL nor DATABASE_BINDING_DIR is set");
  }
}
