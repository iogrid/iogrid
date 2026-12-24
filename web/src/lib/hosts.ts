/**
 * The addresses of this installation that a page shows. They are read when the
 * page is asked for: one image is built for every installation (src/app/layout.tsx
 * keeps Next.js from rendering the pages at build time).
 */

/** Where this website is, without a slash at the end. */
export function siteUrl(): string {
  const url = process.env.AUTH_URL || process.env.NEXTAUTH_URL;
  return url ? new URL(url).origin : "https://iogrid.org";
}

/** Where the API is, without a slash at the end. */
export function apiUrl(): string {
  return (process.env.IOGRID_API_URL || "https://api.iogrid.org").replace(
    /\/+$/,
    "",
  );
}

/** Where build-gateway is, for builds and for demos in the browser, without a slash at the end. */
export function buildUrl(): string {
  return (process.env.IOGRID_BUILD_URL || "https://build.iogrid.org").replace(
    /\/+$/,
    "",
  );
}

/**
 * Host and port of the proxy that customers connect to; empty when this
 * installation has none. gateway-bff has the same setting for the answer to a
 * new customer.
 */
export function proxyEndpoint(): string {
  return process.env.PROXY_ENDPOINT ?? "proxy.iogrid.org:443";
}
