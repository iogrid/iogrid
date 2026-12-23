// Next.js calls this once when the server starts, before the first request.
export async function register() {
  if (process.env.NEXT_RUNTIME === "nodejs") {
    const { queryClient } = await import("@/db/client");
    const { prepareSignInTables } = await import("@/db/sign-in-tables");
    if (queryClient) await prepareSignInTables(queryClient);
  }
}
