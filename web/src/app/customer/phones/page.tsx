import { PortalShell } from "@/components/layout/portal-shell";
import { CUSTOMER_NAV } from "@/app/customer/nav";
import { MyPhones } from "./my-phones";

export const metadata = { title: "My phones — iogrid" };

/** /customer/phones: the phones of a workspace (docs/adr/0008-phones-that-stay.md). Each has a page of its own, /phone/<id>. */
export default function PhonesPage() {
  return (
    <PortalShell
      badge="Customer"
      title="My phones"
      subtitle="Phones in your browser, each with an app of yours. A phone stays until you delete it."
      nav={CUSTOMER_NAV}
      activeHref="/customer/phones"
    >
      <MyPhones />
    </PortalShell>
  );
}
