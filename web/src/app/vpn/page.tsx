import type { Metadata } from "next";
import { headers } from "next/headers";

import { NO_VALUE_TODAY } from "@/content/owner-yes";
import { MAC_USES_MONTH, VPN, VPN_MONTH } from "@/content/products";
import { ButtonLink, Device, Row, Rows, type Os } from "@/design";
import { ask } from "@/lib/door";
import { androidVpnDownloadUrl, apiUrl, macVpnDownloadUrl } from "@/lib/hosts";
import { guestOf, WHO_SEES_WHAT } from "@/lib/vpn";
import { AndroidSteps } from "@/outside/android-steps";
import { Shot } from "@/outside/cards";
import { Outside } from "@/outside/frame";
import { MacSteps } from "@/outside/mac-steps";
import { AndroidDownload, FirstButton, MacDownload } from "@/outside/vpn-download";
import { Globe, HowMany, LivePlaces, PlaceList, WhoNeedsWhich } from "@/outside/world/world";

export const generateMetadata = (): Metadata => {
  const files = [macVpnDownloadUrl() && "on the Mac", androidVpnDownloadUrl() && "on Android"].filter(Boolean).join(" and ");
  return {
    title: "VPN: online from another country",
    description: `Go online from another country with one tap: on the iPhone by invitation${files ? `, ${files} as a download` : " today"}.`,
  };
};

const Coming = ({ os, name }: { os: Os; name: string }) => (
  <Row picture={<Device os={os} />} title={name} more="Coming.">
    <ButtonLink look="line" small href="/soon/vpn" about={`the VPN opens for ${name}`}>
      Tell me when
    </ButtonLink>
  </Row>
);

/** /vpn: on which devices there is a VPN, how it comes onto them, where one can go with it, and what holds for it today. */
export default async function VpnPage() {
  const mac = macVpnDownloadUrl();
  const android = androidVpnDownloadUrl();
  const device = guestOf((await headers()).get("user-agent") ?? "");
  return (
    <Outside>
      <LivePlaces api={apiUrl()}>
        <section className="hero">
          <Globe />
          <div className="words1">
            <h1>Be somewhere else, in one tap.</h1>
            <p className="lead">The VPN of ioGrid. Tap a light on the globe, and websites meet you there.</p>
            <FirstButton guess={device} mac={mac} android={android} invite={ask("vpn")} />
            <HowMany />
          </div>
        </section>

        <section className="sec" id="devices">
          <div className="two">
            <h2 className="h1">On your device.</h2>
            <Rows className="devices">
              <Row picture={<Device os="ios" />} title="iPhone" more="By invitation today.">
                <ButtonLink look="line" small href={ask("vpn")}>
                  Ask for an invitation
                </ButtonLink>
              </Row>
              {mac ? (
                <Row picture={<Device os="mac" />} title="Mac" more={VPN.macNeeds}>
                  <MacDownload look="line" small href={mac} />
                </Row>
              ) : (
                <Coming os="mac" name="Mac" />
              )}
              <Coming os="win" name="Windows" />
              {android ? (
                <Row picture={<Device os="android" />} title="Android" more={VPN.androidNeeds}>
                  <AndroidDownload look="line" small href={android} />
                </Row>
              ) : (
                <Coming os="android" name="Android" />
              )}
              <Coming os="linux" name="Linux" />
            </Rows>
          </div>
        </section>

        {mac ? <MacSteps /> : null}
        {android ? <AndroidSteps /> : null}

        <section className="sec">
          <div className="two mid app2">
            <div className="shots">
              <Shot of="app-off" says="The app with its globe: Where to?" />
              <Shot of="app-on" says="The app on the way to California, with its speed" />
            </div>
            <div>
              <h2 className="h1">Made for one thumb.</h2>
              <p className="lead mt-3">The app for the iPhone can do a little more.</p>
              <Rows>
                <Row
                  title="Extra privacy"
                  more="Your VPN is already encrypted. This adds a second stop. No computer on the way then knows both you and where you go. Off by default."
                />
                <Row title="Leaves things out" more="Ads, dangerous sites or sites for adults, in every app and not only in the browser." />
                <Row title="Goes on by itself" more="With Siri, with the Action button, or when you arrive somewhere." />
              </Rows>
            </div>
          </div>
        </section>

        <section className="sec" id="places">
          <h2 className="h1">Where to?</h2>
          <WhoNeedsWhich>Each of these places is a data center today, and the computers in it are ioGrid’s own.</WhoNeedsWhich>
          <PlaceList />
        </section>
      </LivePlaces>

      <section className="sec" id={WHO_SEES_WHAT}>
        <div className="two">
          <h2 className="h1">Who sees what.</h2>
          <Rows>
            <Row
              title="The computer that you go out through"
              more="It sees which servers you reach and from which address you come, as your internet provider does without a VPN. What you read and write on websites with a lock stays closed to it."
            />
            <Row
              title="Whose computer that is"
              more="Today they are ioGrid’s own, in data centers. Later there are also homes of people who share their connection, each only after a yes of its owner."
            />
            <Row title="Your internet provider, or the WLAN of a hotel" more="They see that you use a VPN, and not what you open." />
            <Row title="ioGrid" more="It knows a number and no name, and counts how much goes through, not what.">
              <ButtonLink look="word" href="/privacy">
                What we keep
              </ButtonLink>
            </Row>
          </Rows>
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">Good to know.</h2>
          <Rows>
            <Row title={`${VPN.freeGB} GB a month are free`} more="On each of your devices." />
            <Row
              title="One paid month counts for five devices"
              more={`${VPN_MONTH} from your balance, and it does not renew itself. You buy it here or in the iPhone app. ${mac && !MAC_USES_MONTH ? "A Mac cannot use it yet. " : ""}${NO_VALUE_TODAY}`}
            >
              <ButtonLink plain look="line" small href="/balance/vpn">
                Buy a month
              </ButtonLink>
            </Row>
            <Row title="In a hotel with a login page" more="Sign in there first, then switch the VPN on." />
          </Rows>
        </div>
      </section>
    </Outside>
  );
}
