/**
 * Whether an address is on the list of administrators, IOGRID_ADMIN_EMAILS:
 * the one gate of this app. An empty list lets nobody in.
 */
export function isAdminEmail(email: string | null | undefined): boolean {
  if (!email) return false;
  return (process.env.IOGRID_ADMIN_EMAILS ?? "")
    .split(",")
    .map((s) => s.trim().toLowerCase())
    .includes(email.toLowerCase());
}
