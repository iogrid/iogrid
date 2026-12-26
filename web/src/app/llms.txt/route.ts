import {
  ALL_PRODUCTS,
  CLOSED,
  GRID_PRICE,
  KEEPING_PRICE,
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

> iogrid (ioGrid) is a distributed compute and bandwidth mesh that turns idle home PCs and Macs into a shared, schedulable fleet. By invitation, customers use their Android or iPhone app on a phone in the browser and have iOS builds made on real Macs. A residential proxy is built and not open yet; containers and GPU jobs are planned. ${OWNERS_ARE_PAID} iogrid is a product of Manassa (https://manassa.om), an Omani technology company.

- Company: iogrid is a product of Manassa (Manassa Technologies LLC, Muscat, Oman).
- Status: ${CLOSED} ${TEST_NETWORK} The website and the prices are public.
- Price of a phone in the browser, by invitation: ${PRODUCTS.phones.price}. A day is the 24 hours from the first paid minute of the phone. What is saved in it costs ${KEEPING_PRICE}, open or paused.
- Price of an iOS build, by invitation: ${PRODUCTS.iosBuild.price}. You pay for both from a balance filled in advance: 1 GRID costs ${GRID_PRICE}, through Ping. What is not open has no price.
- Transparency: a provider sees the category, the customer and the destination of what passes through the machine.
- Source code: https://github.com/iogrid

## Products

${products}
- [VPN](https://iogrid.org/vpn): mesh VPN funded by enterprise customers, not user data. Free 2 GB a month, Plus $2.99, Pro $4.99; command-line program for Linux, iOS app in a closed beta test.
- [$GRID token](https://iogrid.org/token): work token on Solana; 1B supply, halving every 2 years, 2% of revenue burned.

## Pages

- [For customers](https://iogrid.org/customers): phones in the browser and iOS builds, both by invitation: how they work, what they cost, how to ask for an invitation.
- [For providers](https://iogrid.org/providers): one command on a Mac, Linux or Windows machine; what you are paid for and what is planned.
- [Pricing](https://iogrid.org/pricing)
- [Install](https://iogrid.org/install): the install command for Mac, Linux and Windows and how to get one after signing in.
- [Security](https://iogrid.org/security): how builds, phones, homes and accounts are protected, and where to report a hole.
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
