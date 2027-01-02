import * as React from "react";

import { Row, Rows } from "@/design";
import { ANDROID_STEPS } from "@/lib/vpn";

/** What comes after "Download for Android": the phone asks more than after a store, and each question has its reason here. */
export const AndroidSteps = () => (
  <section className="sec" id={ANDROID_STEPS}>
    <div className="two">
      <h2 className="h1" tabIndex={-1}>
        On your Android phone.
      </h2>
      <Rows>
        <Row title="Open the file" more="It is called “iogrid-vpn.apk” and lies in your downloads. Your browser may ask first whether you want to keep it." />
        <Row title="Allow it once" more="Your phone asks whether your browser may install apps. It does so for every app that comes from no store." />
        <Row title="Open ioGrid and choose a place" more="Your phone asks whether the app may set up a VPN. Say yes, and you are there." />
        <Row title="Newer versions" more="The app tells you when there is one. Press “Install”, and your phone asks you once more." />
        <Row title="If your phone says that the app does not fit" more="A few older phones have a chip that it cannot run on yet." />
      </Rows>
    </div>
  </section>
);
