import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { SOON, type SoonKey } from "@/content/products";
import { ButtonLink, Field, HomeDrawing, Row, Rows } from "@/design";
import { whoIsHere } from "@/lib/has-session";
import { linuxVpnHasSign, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { whatComes } from "@/lib/soon";
import { LINUX_PAGE, MAC_STEPS, WINDOWS_PAGE } from "@/lib/vpn";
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

/** /soon/vpn and its like: what is not open yet, without a price and without a day, and one mail when it is. */
export default async function SoonPage(props: Props) {
  const key = await find(props);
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
          {key !== "vpn" ? null : macVpnDownloadUrl() ? (
            <Row title="The Mac has it" more="Download it, and switch it on.">
              <ButtonLink look="line" small href={`/vpn#${MAC_STEPS}`} about="the VPN comes onto a Mac">
                See how
              </ButtonLink>
            </Row>
          ) : (
            <Row title="The Mac too" more="It is not there yet either, and it is on the same list." />
          )}
          {key === "vpn" && windowsVpnDownloadUrl() ? (
            <Row title="Windows has it" more="Download it, and switch it on.">
              <ButtonLink look="line" small href={WINDOWS_PAGE} about="the VPN comes onto Windows">
                See how
              </ButtonLink>
            </Row>
          ) : null}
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
