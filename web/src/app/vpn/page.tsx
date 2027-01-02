import type { Metadata } from "next";
import { headers } from "next/headers";

import { NO_VALUE_TODAY } from "@/content/owner-yes";
import { VPN, VPN_PRICE } from "@/content/products";
import { ButtonLink, Device, Row, Rows, type Os } from "@/design";
import { ask } from "@/lib/door";
import { androidVpnDownloadUrl, apiUrl, homesArePlaces, linuxVpnHasSign, macVpnDownloadUrl, vpnContainerFolderUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { whoIsHere } from "@/lib/has-session";
import { all, deviceOf, LINUX_PAGE, LINUX_STEPS, WHO_SEES_WHAT } from "@/lib/vpn";
import { AndroidSteps } from "@/outside/android-steps";
import { Shot } from "@/outside/cards";
import { Outside } from "@/outside/frame";
import { LinuxSteps } from "@/outside/linux-steps";
import { MacSteps } from "@/outside/mac-steps";
import { VpnInAContainer } from "@/outside/vpn-container";
import { AndroidDownload, FirstButton, MacDownload, WindowsDownload } from "@/outside/vpn-download";
import { WindowsSteps } from "@/outside/windows-steps";
import { Globe, HowMany, LivePlaces, PlaceList, WhoNeedsWhich } from "@/outside/world/world";

export const generateMetadata = (): Metadata => {
  const files = all([macVpnDownloadUrl() && "on the Mac", windowsVpnDownloadUrl() && "on Windows", androidVpnDownloadUrl() && "on Android"]);
  return {
    title: "VPN: online from another country",
    description: `Go online from another country: on the iPhone by invitation, ${files ? `${files} as a download, ` : ""}on Linux from our signed repository.`,
  };
};

const Coming = ({ os, name }: { os: Os; name: string }) => (
  <Row picture={<Device os={os} />} title={name} more="Coming.">
    <ButtonLink look="line" small href="/soon/vpn" about={`the VPN opens for ${name}`}>
      Tell me when
    </ButtonLink>
  </Row>
);

/**
 * /vpn: on which devices there is a VPN, how it comes onto them, where one can go with it, and what holds
 * for it today. The steps for Linux are for whoever sits at a Linux computer, and for `?on=linux`: others have one line.
 * So it is with Windows.
 */
export default async function VpnPage({ searchParams }: { searchParams: Promise<{ on?: string | string[] }> }) {
  const mac = macVpnDownloadUrl();
  const homes = homesArePlaces();
  const windows = windowsVpnDownloadUrl();
  const android = androidVpnDownloadUrl();
  const containers = vpnContainerFolderUrl();
  const device = deviceOf((await headers()).get("user-agent") ?? "");
  const { on } = await searchParams;
  const linux = device === "Linux" || on === "linux";
  const pc = windows && (device === "Windows" || on === "windows");
  // Who is signed in is invited already: for the iPhone he asks for the app.
  const asks = (await whoIsHere()) ? "Ask for the app" : "Ask for an invitation";
  return (
    <Outside>
      <LivePlaces api={apiUrl()}>
        <section className="hero">
          <Globe />
          <div className="words1">
            <h1>Be somewhere else, in one tap.</h1>
            <p className="lead">The VPN of ioGrid. Tap a light on the globe, and websites meet you there.</p>
            <FirstButton guess={device} mac={mac} windows={windows} android={android} invite={ask("vpn")} asks={asks} />
            <HowMany />
          </div>
        </section>

        <section className="sec" id="devices">
          <div className="two">
            <h2 className="h1">On your device.</h2>
            <Rows className="devices">
              <Row picture={<Device os="ios" />} title="iPhone" more="By invitation today.">
                <ButtonLink look="line" small href={ask("vpn")}>
                  {asks}
                </ButtonLink>
              </Row>
              {mac ? (
                <Row picture={<Device os="mac" />} title="Mac" more={VPN.macNeeds}>
                  <MacDownload look="line" small href={mac} />
                </Row>
              ) : (
                <Coming os="mac" name="Mac" />
              )}
              <Row picture={<Device os="linux" />} title="Linux" more={VPN.linuxNeeds}>
                <ButtonLink look="line" small href={linux ? `#${LINUX_STEPS}` : LINUX_PAGE} about="the VPN comes onto Linux">
                  See how
                </ButtonLink>
              </Row>
              {windows ? (
                <Row picture={<Device os="win" />} title="Windows" more={VPN.windowsNeeds}>
                  <WindowsDownload look="line" small href={windows} />
                </Row>
              ) : (
                <Coming os="win" name="Windows" />
              )}
              {android ? (
                <Row picture={<Device os="android" />} title="Android" more={VPN.androidNeeds}>
                  <AndroidDownload look="line" small href={android} />
                </Row>
              ) : (
                <Coming os="android" name="Android" />
              )}
            </Rows>
          </div>
        </section>

        {linux ? <LinuxSteps sign={linuxVpnHasSign()} /> : null}
        {pc ? <WindowsSteps /> : null}
        {mac ? <MacSteps /> : null}
        {android ? <AndroidSteps /> : null}

        {containers ? <VpnInAContainer folder={containers} /> : null}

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
          <WhoNeedsWhich>
            {homes
              ? "Each of these places is a data center, and the computers in it are ioGrid’s own. In some countries the iPhone app also has homes of people who share their connection."
              : "Each of these places is a data center today, and the computers in it are ioGrid’s own."}
          </WhoNeedsWhich>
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
              more={
                homes
                  ? "In a city they are ioGrid’s own, in data centers. A home belongs to somebody who shares their connection and has said yes to it. It sees which servers you reach. The iPhone app keeps your address from it."
                  : "Today they are ioGrid’s own, in data centers. Later there are also homes of people who share their connection, each only after a yes of its owner."
              }
            />
            <Row title="Your internet provider, or the WLAN of a hotel" more="They see that you use a VPN, and not what you open." />
            <Row title="ioGrid" more="It knows a number and no name, or your account if the device is signed in. It counts how much goes through, not what.">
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
            <Row
              title={VPN_PRICE}
              more={`You sign in on your Mac, and get ${VPN.start} GRID once. They are yours for everything in ioGrid, and you may have as many devices as you like. ${NO_VALUE_TODAY}`}
            />
            <Row
              title={`Without a sign-in: ${VPN.freeGB} GB a month`}
              more="On every other device, until it has the sign-in too. When far too many new ones come from one network, we can hold these back there for a time. Your device goes on if it had them before."
            />
            <Row title="In a hotel with a login page" more="Sign in there first, then switch the VPN on." />
          </Rows>
        </div>
      </section>
    </Outside>
  );
}
