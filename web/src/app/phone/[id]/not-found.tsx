import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { VisitorPage } from "@/components/visitor-page";

export default function NoSuchPhone() {
  return (
    <VisitorPage>
      <Message title="This is not the address of a phone." text="A character may be missing.">
        <Button asChild size="lg">
          <a href="/customer/phones">All my phones</a>
        </Button>
      </Message>
    </VisitorPage>
  );
}
