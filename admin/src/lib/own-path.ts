/**
 * The page of this site that `address` leads to, "/" for every other address:
 * callbackUrl comes from the address of the page, which anybody can write.
 */
export function ownPath(address: string | undefined): string {
  const here = "http://here.invalid";
  let url: URL;
  try {
    url = new URL(address ?? "/", here);
  } catch {
    return "/";
  }
  // "/.//elsewhere" has the path "//elsewhere", which is another host.
  if (url.origin !== here || url.pathname.startsWith("//")) return "/";
  return url.pathname + url.search + url.hash;
}
