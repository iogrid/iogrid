import type { Metadata } from "next";

import { NO_VALUE_TODAY } from "@/content/owner-yes";
import { VPN, VPN_MONTH } from "@/content/products";
import { ButtonLink, Row, Rows } from "@/design";
import { ask } from "@/lib/door";
import { apiUrl } from "@/lib/hosts";
import { Shot } from "@/outside/cards";
import { Outside } from "@/outside/frame";
import { Globe, HowMany, LivePlaces, PlaceList, WhoNeedsWhich } from "@/outside/world/world";

export const metadata: Metadata = {
  title: "VPN for the iPhone",
  description: "Go online from another country with one tap. An app for the iPhone, by invitation today.",
};

/** /vpn: what the app for the iPhone does, where one can go with it, and what holds for it today. */
export default function VpnPage() {
  return (
    <Outside>
      <LivePlaces api={apiUrl()}>
        <section className="hero">
          <Globe />
          <div className="words1">
            <h1>Be somewhere else, in one tap.</h1>
            <p className="lead">The VPN of ioGrid for your iPhone. Tap a light on the globe, and websites meet you there.</p>
            <div className="row">
              <ButtonLink className="go" href={ask("vpn")}>
                Ask for an invitation
              </ButtonLink>
              <ButtonLink look="line" href="#places">
                See all places
              </ButtonLink>
            </div>
            <p className="soft small">For the iPhone, by invitation today.</p>
            <HowMany />
          </div>
        </section>

        <section className="sec">
          <div className="two mid app2">
            <div className="shots">
              <Shot of="app-off" says="The app with its globe: Where to?" />
              <Shot of="app-on" says="The app on the way to California, with its speed" />
            </div>
            <div>
              <h2 className="h1">Made for one thumb.</h2>
              <Rows>
                <Row title="Extra privacy" more="Your VPN is already encrypted. This adds a second stop, so no computer on the way knows both you and where you go." />
                <Row title="Leaves things out" more="Ads, dangerous sites or sites for adults, in every app and not only in the browser." />
                <Row title="Closed to those around you" more="What you open stays closed to your internet provider and to the WLAN of a hotel. They see only that you use a VPN." />
                <Row title="Goes on by itself" more="With Siri, with the Action button, or when you arrive somewhere." />
              </Rows>
            </div>
          </div>
        </section>

        <section className="sec" id="places">
          <h2 className="h1">Where to?</h2>
          <WhoNeedsWhich />
          <PlaceList />
        </section>
      </LivePlaces>

      <section className="sec">
        <div className="two">
          <h2 className="h1">Good to know.</h2>
          <Rows>
            <Row title={`${VPN.freeGB} GB a month are free`} more={`${VPN_MONTH} from your balance. You buy it in the app, and it does not renew itself. ${NO_VALUE_TODAY}`} />
            <Row title="Whose computers these are" more="Today they are ioGrid’s own. The homes of people are coming, each only after a yes of its owner." />
            <Row title="Android, Windows, Linux and Mac" more="These are coming.">
              <ButtonLink look="line" small href="/soon/vpn">
                Tell me when
              </ButtonLink>
            </Row>
          </Rows>
        </div>
      </section>
    </Outside>
  );
}
