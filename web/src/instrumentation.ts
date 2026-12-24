// Next.js calls this once when the server starts, before the first request.
export async function register() {
  if (process.env.NEXT_RUNTIME === "nodejs") {
    const { newClient } = await import("@/db/client");
    const { prepareSignInTables } = await import("@/db/sign-in-tables");
    if (newClient) await prepareSignInTables(newClient);
    else console.error("nobody can sign in, and /readyz stays at 503: neither DATABASE_URL nor DATABASE_BINDING_DIR is set");
  }
}
