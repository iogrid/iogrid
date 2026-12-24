import { ALL_PRODUCTS, PRODUCTS, label } from "@/content/products";

export const dynamic = "force-static";

const products = ALL_PRODUCTS.map(
  (p) => `- [${label(p)}](https://iogrid.org${p.page}): ${p.summary}`,
).join("\n");

/** The summary of the site for AI assistants (llmstxt.org). */
const TEXT = `# iogrid

> iogrid (ioGrid) is a distributed compute and bandwidth mesh that turns idle home PCs and Macs into a shared, schedulable fleet. Customers buy the residential proxy; iOS builds are in preparation, containers and GPU jobs are planned. A provider's share of each job is recorded in $GRID; paying out is not open yet. iogrid is a product of Manassa (https://manassa.om), an Omani technology company.

- Company: iogrid is a product of Manassa (Manassa Technologies LLC, Muscat, Oman).
- Status: private beta. The marketing site and pricing are public; customer and provider accounts open with the beta.
- Pricing (USD, USDC or $GRID): ${PRODUCTS.proxy.price} for the residential proxy.
- Transparency: per-byte audit for customers and providers; quarterly transparency reports.
- Source code: https://github.com/iogrid

## Products

${products}
- [VPN](https://iogrid.org/vpn): mesh VPN funded by enterprise customers, not user data. Free 2 GB a month, Plus $2.99, Pro $4.99; command-line program for Mac and Linux, iOS app in a closed beta test.
- [$GRID token](https://iogrid.org/token): work token on Solana; 1B supply, halving every 2 years, 2% of revenue burned.

## Pages

- [For customers](https://iogrid.org/customers): what is on sale, what is in preparation, how to start.
- [For providers](https://iogrid.org/providers): one command on a Mac, Linux or Windows machine; what is recorded for you and what is planned.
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
