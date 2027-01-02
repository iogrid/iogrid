import { ButtonLink, CodeLine, Details } from "@/design";
import { vpnContainerCommands } from "@/lib/pairing";

const GUIDE = "https://github.com/iogrid/iogrid/blob/main/installer/README.md#the-vpn-as-a-container";

/** For a server at home: the VPN for some of its containers, in the words of installer/README.md. */
export function VpnInAContainer({ folder }: { folder: string }) {
  const { load, start } = vpnContainerCommands(folder);
  return (
    <section className="sec" id="containers">
      <div className="two">
        <h2 className="h1">On a server at home.</h2>
        <div>
          <p>With Docker or Podman on Linux you give another country to some containers, and the rest of the computer stays as it is.</p>
          <Details title="Show me how">
            <ol className="ol">
              <li>
                <b>Load it</b>
                <CodeLine>{load}</CodeLine>
              </li>
              <li>
                <b>Start it with your country</b>
                <CodeLine>{start}</CodeLine>
                <p className="soft mt-1">
                  Here it is Germany, de. Another one later: <code className="break-words">docker exec vpn iogrid-vpn on gb</code>. With Podman, write podman for
                  docker.
                </p>
              </li>
              <li>
                <b>Let others go out through it</b>
                <p>
                  Put <code className="break-words">--network container:vpn --cap-drop NET_RAW</code> into the command of each. In a compose file it is{" "}
                  <code className="break-words">network_mode: service:vpn</code> and <code className="break-words">cap_drop: [NET_RAW]</code>.
                </p>
              </li>
            </ol>
            <p className="mt-4">
              Without the VPN they reach nothing on the internet, also after <code className="break-words">docker exec vpn iogrid-vpn off</code>. New
              versions of the VPN come by themselves.
            </p>
            <p className="mt-4">
              <ButtonLink look="word" href={GUIDE}>
                More, and how to take it away again
              </ButtonLink>
            </p>
          </Details>
        </div>
      </div>
    </section>
  );
}
