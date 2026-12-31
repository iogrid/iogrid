/**
 * The way to the administrator view, for whoever may use it. It is a website of its own with a sign-in of its own, which
 * decides who comes in (admin/src/middleware.ts); here the same list only says who is shown the way.
 */
export function adminFor(email: string | null | undefined): string | undefined {
  const all = (process.env.IOGRID_ADMIN_EMAILS ?? "").toLowerCase().split(",").map((one) => one.trim()).filter(Boolean);
  const url = process.env.IOGRID_ADMIN_URL;
  return email && url && all.includes(email.toLowerCase()) ? url : undefined;
}
