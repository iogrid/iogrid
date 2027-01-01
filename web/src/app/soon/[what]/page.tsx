import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { SOON, type SoonKey } from "@/content/products";
import { ButtonLink, Field, HomeDrawing, Row, Rows } from "@/design";
import { whoIsHere } from "@/lib/has-session";
import { androidVpnDownloadUrl, macVpnDownloadUrl } from "@/lib/hosts";
import { ANDROID_STEPS, MAC_STEPS } from "@/lib/vpn";
import { tellMe } from "@/outside/actions";
import { Outside } from "@/outside/frame";
import { TellMe } from "@/outside/tell-me";

type Props = { params: Promise<{ what: string }> };

const find = async ({ params }: Props): Promise<SoonKey> => {
  const { what } = await params;
  return Object.hasOwn(SOON, what) ? (what as SoonKey) : notFound();
};

export async function generateMetadata(props: Props): Promise<Metadata> {
  const { opens, what } = SOON[await find(props)];
  return { title: `Not open yet: when ${opens}`, description: `Not open yet: ${what}` };
}

/** /soon/vpn and its like: what is not open yet, without a price and without a day, and one mail when it is. */
export default async function SoonPage(props: Props) {
  const key = await find(props);
  const { closed, what, more } = SOON[key];
  const mail = (await whoIsHere())?.email;
  return (
    <Outside>
      <Field tone="night" className="head">
        <div className="in1 two mid">
          <TellMe thing={key} title={closed} lead={what} mail={mail ?? undefined} tellMe={tellMe} />
          {key === "vpn" ? (
            <div className="hide-m tall" style={{ justifySelf: "center" }}>
              <HomeDrawing large />
            </div>
          ) : null}
        </div>
      </Field>
      <section className="sec">
        <Rows>
          {key !== "vpn"
            ? null
            : ([["The Mac", macVpnDownloadUrl(), MAC_STEPS], ["Android", androidVpnDownloadUrl(), ANDROID_STEPS]] as const).map(([name, file, steps]) =>
                file ? (
                  <Row key={name} title={`${name} has it`} more="Download it, and switch it on.">
                    <ButtonLink look="line" small href={`/vpn#${steps}`} about={name}>
                      See how
                    </ButtonLink>
                  </Row>
                ) : (
                  <Row key={name} title={`${name} too`} more="It is not there yet either, and it is on the same list." />
                ),
              )}
          {more.map(([title, text]) => (
            <Row key={title} title={title} more={text} />
          ))}
        </Rows>
      </section>
    </Outside>
  );
}
