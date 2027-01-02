import {
  CLOSED,
  GRID_PRICE,
  KEEPING_PRICE,
  OWNERS_ARE_PAID,
  PRODUCTS,
  SOON,
  TEST_NETWORK,
  VPN,
} from "@/content/products";
import { notOpenYet, whatComes } from "@/lib/soon";

/** Not when the image is built: what is open is a setting of the installation. */
export const dynamic = "force-dynamic";

const soon = () =>
  notOpenYet().map((key) => `- [${SOON[key].name} (not open yet)](https://iogrid.org/soon/${key}): not open yet. ${whatComes(key)}`).join("\n");

/** The summary of the site for AI assistants (llmstxt.org). */
const text = () => `# ioGrid

> By invitation, people open an Android in the browser (an iPhone is for a few today, and for more later), with an app of their own or without one, and have iPhone and Android apps built. All of it runs on the Macs of other people, who earn with them. ${OWNERS_ARE_PAID} ioGrid is a product of Manassa (https://manassa.om), an Omani technology company.

- Company: ioGrid is a product of Manassa (Manassa Technologies LLC, Muscat, Oman).
- Status: ${CLOSED} ${TEST_NETWORK} The website and the prices are public.
- Price of a phone in the browser, by invitation: ${PRODUCTS.phones.price}. A day is the 24 hours from the first paid minute of the phone. What is saved in it costs ${KEEPING_PRICE}, open or paused.
- Price of an iOS build, by invitation: ${PRODUCTS.iosBuild.price}. You pay for both from a balance filled in advance: 1 GRID costs ${GRID_PRICE}, through Ping. What is not open has no price.
- Which apps: your own, as a file, or none: the phone has a browser, and an app can come later. For Android a .apk; for an iPhone a .zip that your tool builds for ioGrid. There is no App Store and no Play Store on these phones, and they cannot call.
- Source code: https://github.com/iogrid

## Pages

- [Start](https://iogrid.org/): the five services, for both sides.
- [A phone in your browser](https://iogrid.org/phone), by invitation: what it is good for, what it costs, and what is asked often.
- [The VPN](https://iogrid.org/vpn): which devices have it, how it comes onto them, what it costs, and who sees what. It is free up to ${VPN.freeGB} GB a month on each device.
- [Prices](https://iogrid.org/prices)
- [What works today](https://iogrid.org/today), and what is not open yet
- [Ask for an invitation](https://iogrid.org/ask)
- [Help](https://iogrid.org/help): also how apps, homes and accounts are protected, and where to report a hole.
- [For the owner of a Mac](https://iogrid.org/providers): what it needs and what it brings.
- [Install](https://iogrid.org/install): the install command for Mac, Linux and Windows and how to get one after signing in.

## Not open yet

${soon()}
`;

export function GET() {
  return new Response(text(), {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
}
