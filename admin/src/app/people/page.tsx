import { Shell } from "@/components/layout/shell";
import { ButtonLink, Head, Row, Rows } from "@/design";

export const metadata = { title: "People" };

const LISTS = [
  { href: "/asked", title: "Who asked", more: "Who left an address at the website, and who is invited" },
  { href: "/providers", title: "Macs", more: "Every machine that was added, what it is, and whether it may work" },
  { href: "/credit", title: "Balances", more: "Give GRID, take it back, stop a balance, payments that are not in one yet" },
];

/** People: everybody and everything of theirs. */
export default function PeoplePage() {
  return (
    <Shell here="people">
      <Head title="People" lead="Who asked, their Macs and their balances." />
      <div className="sec end">
        <Rows>
          {LISTS.map(({ href, title, more }) => (
            <Row key={href} title={title} more={more}>
              <ButtonLink href={href} look="line" small about={title}>
                Open
              </ButtonLink>
            </Row>
          ))}
        </Rows>
      </div>
    </Shell>
  );
}
