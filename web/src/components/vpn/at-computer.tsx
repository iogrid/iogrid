"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Row, Switch, Tag } from "@/design";
import { useFresh } from "@/lib/use-while-seen";
import { VPN_HOME, VPN_PAGE, type VpnHome } from "@/lib/vpn";

const NAME = "Your own iPhone, through this internet";

/**
 * The one line on the page of a computer, in its list "What it may do". Without a word from the service, and while
 * the VPN is off or not offered there, there is no line.
 */
export function OwnDevicesRow({ computer }: { computer: string }) {
  const { value } = useFresh<VpnHome>(VPN_HOME);
  const its = value?.on ? value.computers?.find((c) => c.id === computer) : undefined;
  if (!its?.offered) return null;
  const devices = value?.devices?.filter((d) => d.computer === computer).map((d) => d.name) ?? [];
  // The yes lies at the computer, and one that is silent does not say it.
  const is = its.yes ? "On" : its.there ? "Off" : null;
  return (
    <Row
      title={NAME}
      more={
        <>
          {is === "Off" ? "Off. You can switch it on at the computer itself." : is === null ? "It is silent, so nobody goes out through it now." : devices.length > 0 ? `On, for ${devices.join(", ")}.` : "On. No device uses it yet."} It
          brings nothing and costs nothing. <Link href={VPN_PAGE as Route}>{its.yes || devices.length > 0 ? "My devices" : "How it works"}</Link>
        </>
      }
    >
      {is ? <Tag>{is}</Tag> : null}
    </Row>
  );
}

/** The switch for /connect, where the owner says yes at the computer. It begins as the computer has said it: off, until its owner wants it. */
export const OwnDevicesSwitch = ({ on, onSwitch }: { on: boolean; onSwitch: (on: boolean) => void }) => (
  <Row title={NAME} more="Only for you. Your iPhone can go into the internet through this computer from everywhere. Websites then see your home.">
    <Switch on={on} label={NAME} onSwitch={onSwitch} />
  </Row>
);
