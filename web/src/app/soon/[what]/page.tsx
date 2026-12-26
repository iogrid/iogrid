import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { SOON, type SoonKey } from "@/content/products";
import { Field, HomeDrawing, Row, Rows } from "@/design";
import { auth } from "@/lib/auth";
import { hasSession } from "@/lib/has-session";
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
  const mail = (await hasSession()) ? (await auth())?.user?.email : undefined;
  return (
    <Outside>
      <Field tone="night" className="head">
        <div className="in1 two mid">
          <TellMe thing={key} title={closed} lead={key === "vpn" ? `It will hide where you are: ${what.charAt(0).toLowerCase()}${what.slice(1)}` : what} mail={mail ?? undefined} tellMe={tellMe} />
          {key === "vpn" ? (
            <div className="hide-m tall" style={{ justifySelf: "center" }}>
              <HomeDrawing large />
            </div>
          ) : null}
        </div>
      </Field>
      <section className="sec">
        <Rows>
          {more.map(([title, text]) => (
            <Row key={title} title={title} more={text} />
          ))}
        </Rows>
      </section>
    </Outside>
  );
}
