import {
  CLOSED,
  GRID_PRICE,
  KEEPING_PRICE,
  OWNERS_ARE_PAID,
  PRODUCTS,
  SOON,
  SOON_KEYS,
  TEST_NETWORK,
} from "@/content/products";

export const dynamic = "force-static";

const soon = SOON_KEYS.map((key) => `- [${SOON[key].name} (not open yet)](https://iogrid.org/soon/${key}). Not open yet: ${SOON[key].what}`).join("\n");

/** The summary of the site for AI assistants (llmstxt.org). */
const TEXT = `# ioGrid

> By invitation, people open an iPhone or Android in the browser, with an app of their own or without one, and have iPhone and Android apps built. All of it runs on the Macs of other people, who earn with them. ${OWNERS_ARE_PAID} ioGrid is a product of Manassa (https://manassa.om), an Omani technology company.

- Company: ioGrid is a product of Manassa (Manassa Technologies LLC, Muscat, Oman).
- Status: ${CLOSED} ${TEST_NETWORK} The website and the prices are public.
- Price of a phone in the browser, by invitation: ${PRODUCTS.phones.price}. A day is the 24 hours from the first paid minute of the phone. What is saved in it costs ${KEEPING_PRICE}, open or paused.
- Price of an iOS build, by invitation: ${PRODUCTS.iosBuild.price}. You pay for both from a balance filled in advance: 1 GRID costs ${GRID_PRICE}, through Ping. What is not open has no price.
- Which apps: your own, as a file, or none: the phone has a browser, and an app can come later. For Android a .apk; for an iPhone a .zip that your tool builds for ioGrid. There is no App Store and no Play Store on these phones, and they cannot call.
- Source code: https://github.com/iogrid

## Pages

- [Start](https://iogrid.org/): one network of people's own computers: what one can share and what one can use.
- [What you can use](https://iogrid.org/use): the five services, and which of them run today.
- [Phones](https://iogrid.org/use/phones): an iPhone or Android in the browser, by invitation.
- [Prices](https://iogrid.org/prices)
- [What works today](https://iogrid.org/today), and what is not open yet
- [Ask for an invitation](https://iogrid.org/ask)
- [Help](https://iogrid.org/help): also how apps, homes and accounts are protected, and where to report a hole.
- [Share a computer](https://iogrid.org/macs/new): a Mac earns today; Windows and Linux computers can be connected and earn nothing yet.
- [For the owner of a Mac](https://iogrid.org/providers): what it needs and what it brings.
- [Install](https://iogrid.org/install): the install command for Mac, Linux and Windows and how to get one after signing in.

## Not open yet

${soon}
`;

export function GET() {
  return new Response(TEXT, {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
}
