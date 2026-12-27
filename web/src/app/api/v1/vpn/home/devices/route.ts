/**
 * POST /api/v1/vpn/home/devices, for the form on /use/vpn: makes the settings file for one device and gives it to
 * the browser, once (docs/adr/0016). An iPhone takes such a file only as the answer to a change of page, so this
 * is a form and no call of a script. Nothing of the file stands in an address, and no script of ours sees it.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";
import { mayUseLink } from "@/lib/open-link";
import { isReason, VPN_PAGE } from "@/lib/vpn";

export const dynamic = "force-dynamic";

/** Back to the page. It says why, and whoever was signed out gets to the door from there. */
const back = (why?: unknown) => new Response(null, { status: 303, headers: { location: `${VPN_PAGE}${isReason(why) ? `#${why}` : "#failed"}`, "cache-control": "no-store" } });

export async function POST(req: NextRequest) {
  // No other website orders one for somebody who is signed in here.
  if (!mayUseLink(req)) return back();
  const form = await req.formData().catch(() => new FormData());
  const word = (name: string) => String(form.get(name) ?? "");
  const answer = await proxyToBff(
    new NextRequest(req.url, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ computer: word("computer"), name: word("name") }),
    }),
    { stream: true },
  );
  if (answer.status !== 201) {
    const said = await answer.json().catch(() => null);
    return back(said?.error ?? said?.code);
  }
  const headers = new Headers({ "cache-control": "no-store", "x-content-type-options": "nosniff" });
  for (const name of ["content-type", "content-disposition"]) {
    const value = answer.headers.get(name);
    if (value) headers.set(name, value);
  }
  return new Response(answer.body, { headers });
}
