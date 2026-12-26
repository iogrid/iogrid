import {
  ALL_PRODUCTS,
  CLOSED,
  GRID_PRICE,
  OWNERS_ARE_PAID,
  PRODUCTS,
  TEST_NETWORK,
  label,
} from "@/content/products";

export const dynamic = "force-static";

const products = ALL_PRODUCTS.map(
  (p) => `- [${label(p)}](https://iogrid.org${p.page}): ${p.summary}`,
).join("\n");

/** The summary of the site for AI assistants (llmstxt.org). */
const TEXT = `# iogrid

> iogrid (ioGrid) is a distributed compute and bandwidth mesh that turns idle home PCs and Macs into a shared, schedulable fleet. Customers buy the residential proxy; iOS builds run by invitation, containers and GPU jobs are planned. ${OWNERS_ARE_PAID} iogrid is a product of Manassa (https://manassa.om), an Omani technology company.

- Company: iogrid is a product of Manassa (Manassa Technologies LLC, Muscat, Oman).
- Status: ${CLOSED} ${TEST_NETWORK} The website and the prices are public.
- Pricing (USD, USDC or $GRID): ${PRODUCTS.proxy.price} for the residential proxy.
- iOS builds, by invitation: ${PRODUCTS.iosBuild.price}, from a balance filled in advance. 1 GRID costs ${GRID_PRICE}, through Ping.
- Transparency: per-byte audit for customers and providers; quarterly transparency reports.
- Source code: https://github.com/iogrid

## Products

${products}
- [VPN](https://iogrid.org/vpn): mesh VPN funded by enterprise customers, not user data. Free 2 GB a month, Plus $2.99, Pro $4.99; command-line program for Linux, iOS app in a closed beta test.
- [$GRID token](https://iogrid.org/token): work token on Solana; 1B supply, halving every 2 years, 2% of revenue burned.

## Pages

- [For customers](https://iogrid.org/customers): what is on sale, what runs by invitation, how to start.
- [For providers](https://iogrid.org/providers): one command on a Mac, Linux or Windows machine; what you are paid for and what is planned.
- [Pricing](https://iogrid.org/pricing)
- [Install](https://iogrid.org/install): the install command for Mac, Linux and Windows and how to get one after signing in.
- [Security](https://iogrid.org/security): threat model, secrets, supply-chain attestation, runtime defence, responsible disclosure.
- [Transparency](https://iogrid.org/transparency) · [About](https://iogrid.org/about) · [Docs](https://iogrid.org/docs)

## Related

- [Manassa](https://manassa.om/llms.txt): the parent company and its other products.
- [agenity](https://agenity.org/llms.txt): AI-agent collaboration mesh that uses iogrid for discovery.
`;

export function GET() {
  return new Response(TEXT, {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
}
