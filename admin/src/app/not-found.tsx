import { ButtonLink } from "@/design";

import { Door } from "./account/door";

export const metadata = { title: "This page is not here" };

/** For every address that leads nowhere, with status 404. It shows nothing of what is behind the sign-in. */
export default function NotFound() {
  return (
    <Door title="This page is not here." lead="Perhaps the address has a mistake, or the page has moved.">
      <ButtonLink href="/">To the first page</ButtonLink>
    </Door>
  );
}
