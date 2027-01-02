import type { Metadata } from "next";
import { notFound, redirect } from "next/navigation";

import { SOON, type SoonKey, VPN } from "@/content/products";
import { ButtonLink, Field, HomeDrawing, Row, Rows } from "@/design";
import { whoIsHere } from "@/lib/has-session";
import { androidVpnDownloadUrl, linuxVpnHasSign, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { whatComes } from "@/lib/soon";
import { ANDROID_STEPS, LINUX_PAGE, MAC_STEPS, WINDOWS_PAGE } from "@/lib/vpn";
import { tellMe } from "@/outside/actions";
import { Outside } from "@/outside/frame";
import { TellMe } from "@/outside/tell-me";

type Props = { params: Promise<{ what: string }> };

const find = async ({ params }: Props): Promise<SoonKey> => {
  const { what } = await params;
  return Object.hasOwn(SOON, what) ? (what as SoonKey) : notFound();
};

export async function generateMetadata(props: Props): Promise<Metadata> {
  const key = await find(props);
  return { title: `Not open yet: when ${SOON[key].opens}`, description: `Not open yet: ${whatComes(key)}` };
}

/** What has the VPN with a package of its own already, and where its page says how. */
const haveIt = () =>
  ([
    ["The Mac", `/vpn#${MAC_STEPS}`, "a Mac", macVpnDownloadUrl()],
    ["Windows", WINDOWS_PAGE, "Windows", windowsVpnDownloadUrl()],
    ["Android", `/vpn#${ANDROID_STEPS}`, "an Android phone", androidVpnDownloadUrl()],
  ] as const).filter(([, , , file]) => file);

/** /soon/vpn and its like: what is not open yet, without a price and without a day, and one mail when it is. */
export default async function SoonPage(props: Props) {
  const key = await find(props);
  if (!whatComes(key)) redirect(VPN.page);
  const { closed, more } = SOON[key];
  const mail = (await whoIsHere())?.email;
  return (
    <Outside>
      <Field tone="night" className="head">
        <div className="in1 two mid">
          <TellMe thing={key} title={closed} lead={whatComes(key)} mail={mail ?? undefined} tellMe={tellMe} />
          {key === "vpn" ? (
            <div className="hide-m tall" style={{ justifySelf: "center" }}>
              <HomeDrawing large />
            </div>
          ) : null}
        </div>
      </Field>
      <section className="sec">
        <Rows>
          {key === "vpn" ? haveIt().map(([name, href, it]) => (
            <Row key={name} title={`${name} has it`} more="Download it, sign in, and switch it on.">
              <ButtonLink look="line" small href={href} about={`the VPN comes onto ${it}`}>
                See how
              </ButtonLink>
            </Row>
          )) : null}
          {key === "vpn" ? (
            <Row title="Linux has it" more={linuxVpnHasSign() ? "With a switch on the desktop, from our signed repository." : "A command today, from our signed repository."}>
              <ButtonLink look="line" small href={LINUX_PAGE} about="the VPN comes onto Linux">
                See how
              </ButtonLink>
            </Row>
          ) : null}
          {more.map(([title, text]) => (
            <Row key={title} title={title} more={text} />
          ))}
        </Rows>
      </section>
    </Outside>
  );
}
