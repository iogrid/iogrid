import * as React from "react";

import { Row, Rows } from "@/design";
import { WINDOWS_STEPS } from "@/lib/vpn";

/** What comes after "Download for Windows", in the words of the package itself (installer/windows/vpn). */
export const WindowsSteps = () => (
  <section className="sec" id={WINDOWS_STEPS}>
    <div className="two">
      <h2 className="h1" tabIndex={-1}>
        On your Windows PC.
      </h2>
      <Rows>
        <Row
          title="Open the file"
          more="It is called “iogrid-vpn-windows-x64.msi” and lies in your downloads. If your browser holds it back, choose “Keep”. Windows warns about it, because it is not signed yet. Press “More info”, then “Run anyway”."
        />
        <Row title="Press “Agree and install”" more="Windows asks for your permission, because all of the internet of this PC goes through the VPN while it is on. It says “Unknown publisher”. That is right today, so take the file only from this page." />
        <Row title="Switch it on" more="The sign of ioGrid is beside the clock, maybe behind the small arrow there. Click it, choose a place and press the switch." />
        <Row title="Use your month here" more="Click the sign, choose “I have a month on another device”, and paste the code of your month." />
        <Row title="Printers and disks beside you" more="They stay open in a network that Windows calls private. In one that it calls public they are closed while the VPN is on." />
        <Row title="If it does not open at all" more="Some PCs with Windows 11 open only signed apps. Windows calls that “Smart App Control”. Leave it on: our VPN will open there as soon as it is signed." />
        <Row title="Switch it off before you end it by force" more="In rare cases Windows restarts when the Task Manager ends the VPN while it is on." />
        <Row title="You can take it away again" more="In the settings of Windows, under “Apps”, choose ioGrid VPN." />
      </Rows>
    </div>
  </section>
);
