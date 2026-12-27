"use client";

import * as React from "react";

import { Button } from "@/design";
import { payAndOpen, useCameBack, type Offer } from "@/lib/pay-and-open";
import { why } from "@/lib/phones";
import { isRefused, usePurchase } from "@/lib/purchase";

/** For a phone that has no GRID left: he pays on the page of Ping, comes back into the phone, and it opens. */
export function BuyAndOpen({ workspace, id, offer, goesOn }: { workspace: string; id: string; offer: Offer; goesOn?: boolean }) {
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  const purchase = usePurchase(workspace, "phone");
  useCameBack(() => setBusy(false));
  const go = async () => {
    setBusy(true);
    setMistake(undefined);
    try {
      await payAndOpen(offer, workspace, id, purchase.id(offer.units, offer.shop));
    } catch (e) {
      if (isRefused(e)) purchase.over();
      setBusy(false);
      setMistake(why(e));
    }
  };
  return (
    <>
      <Button busy={busy} onClick={() => void go()}>
        {goesOn ? `Buy ${offer.grid} GRID, and it goes on` : `Buy for ${offer.price} and open it`}
      </Button>
      {mistake ? (
        <p role="alert" className="mistake" style={{ flexBasis: "100%", margin: 0 }}>
          You could not pay. {mistake}
        </p>
      ) : null}
    </>
  );
}
