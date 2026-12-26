/**
 * What iogrid sells to customers: the one place with the name, the state and
 * the price of each kind of work. The pages, the menu, the footer, llms.txt and
 * the sitemap take them from here, and src/test/what-we-sell.test.tsx holds
 * every public page against it.
 *
 * Only work that is "available" can be ordered. Work "by invitation" runs and
 * costs its price, but we hand out the keys for it (#868): no page offers it for
 * order. A state changes together with the code that makes the work run: #864
 * for containers and GPU jobs.
 */
export type Product = {
  name: string;
  /** Its page on this site. */
  page: string;
  /** What it is, in sentences that are true in its present state. */
  summary: string;
} & (
  | { state: "available"; price: string }
  | { state: "by invitation"; price: string }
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
      "Your Xcode project is built on a real Mac with an Apple chip, in a virtual machine of its own, and you download the finished app.",
    state: "by invitation",
    price: "0.5 GRID per started minute",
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

/** What 1 GRID costs, and what the owner of a Mac gets of each paid build (billing-svc has both). */
export const GRID_PRICE = "0.08 US dollars";
export const OWNER_SHARE = "85%";

/** Stands wherever a page speaks of $GRID that is paid or bought. */
export const TEST_NETWORK = "ioGrid runs on a test network, and its $GRID has no value.";
/** The one kind of work that is paid out; shared bandwidth is only recorded (ADR 0009). */
export const OWNERS_ARE_PAID = `The owner of a Mac gets ${OWNER_SHARE} of what a customer pays for a build on it, in $GRID on a test network, without value.`;
/** Who can use it today. */
export const CLOSED = "ioGrid is closed: who is invited signs in.";

/** The name, with the state behind it as long as not everybody can order the work. */
export function label(product: Product): string {
  return product.state === "available"
    ? product.name
    : `${product.name} (${product.state})`;
}
