/**
 * What iogrid sells to customers: the one place with the name, the state and
 * the price of each kind of work. The pages, the menu, the footer, llms.txt and
 * the sitemap take them from here, and src/test/what-we-sell.test.tsx holds
 * every public page against it.
 *
 * Only work that is "available" can be ordered. A state changes together with
 * the code that makes the work run: #861 for iOS builds, #864 for containers
 * and GPU jobs.
 */
export type Product = {
  name: string;
  /** Its page on this site. */
  page: string;
  /** What it is, in sentences that are true in its present state. */
  summary: string;
} & (
  | { state: "available"; price: string }
  | { state: "in preparation"; plannedPrice: string; issue: number }
  | { state: "planned"; issue: number }
);

export const PRODUCTS = {
  proxy: {
    name: "Residential proxy",
    page: "/proxy",
    summary:
      "SOCKS5 and HTTP CONNECT on opted-in residential IPs, geo-targeted, session-sticky, with cryptographic audit.",
    state: "available",
    price: "$0.40 per GB",
  },
  iosBuild: {
    name: "iOS builds",
    page: "/ios-build",
    summary:
      "Planned: your Xcode project is built on a real Mac with an Apple chip, in a virtual machine of its own, and you download the finished app.",
    state: "in preparation",
    plannedPrice: "$0.04 per minute",
    issue: 861,
  },
  containers: {
    name: "Containers",
    page: "/compute",
    summary: "Planned: your containers run on idle home PCs and Macs.",
    state: "planned",
    issue: 864,
  },
  gpu: {
    name: "GPU jobs",
    page: "/gpu",
    summary: "Planned: your jobs run on idle graphics cards.",
    state: "planned",
    issue: 864,
  },
} as const satisfies Record<string, Product>;

export const ALL_PRODUCTS: Product[] = Object.values(PRODUCTS);

/** The name, with the state behind it as long as the work cannot be ordered. */
export function label(product: Product): string {
  return product.state === "available"
    ? product.name
    : `${product.name} (${product.state})`;
}
