import { Message } from "@/components/visitor-message";
import { VisitorPage } from "@/components/visitor-page";
import { NOT_WHOLE } from "@/lib/install/words";

export default function NotWhole() {
  return (
    <VisitorPage>
      <Message title={NOT_WHOLE.title} text={NOT_WHOLE.text} />
    </VisitorPage>
  );
}
