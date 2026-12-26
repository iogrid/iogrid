/**
 * Whether this website is closed: then only the invited sign in
 * (docs/adr/0010-invited-only.md). Whatever is written into the setting closes
 * it, but for nothing and "false". For the middleware too, so without anything
 * of Node.
 */
export function isClosed(): boolean {
  return !["", "false"].includes(process.env.IOGRID_PRIVATE_BETA ?? "");
}
