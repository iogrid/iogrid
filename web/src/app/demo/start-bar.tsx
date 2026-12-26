import { Check } from "lucide-react";

import { STEPS, secondsLeft, type Progress } from "@/lib/demo/progress";
import { useVoice } from "@/lib/demo/voice";
import { STEP_NAMES, TAKES_LONGER, TELLS_YOU, timeLeft } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

/**
 * How far the start is, with its steps by name. While nobody knows it (in the line, or before the
 * first message) the bar stands still and has no value. The page's own status reads each step
 * aloud, once; nothing here is live.
 */
export function StartBar({ progress, late }: { progress?: Progress; late: boolean }) {
  const { start, steps } = useVoice();
  const names = { ...STEP_NAMES, ...steps };
  const at = progress ? STEPS.indexOf(progress.step) : -1;
  const left = progress && secondsLeft(progress);
  const time = late ? TAKES_LONGER : at < 1 ? "The bar starts when a machine is working for you" : timeLeft(left ?? 0);
  const share = progress?.share ?? 0;
  const known = at > 0;
  return (
    <div className="mt-4">
      <div
        role="progressbar"
        aria-label={start}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={known ? Math.floor(share * 100) : undefined}
        aria-valuetext={progress && `${names[progress.step]}. ${time}.`}
        className="h-3 overflow-hidden rounded-full bg-muted ring-1 ring-inset ring-border forced-colors:border"
      >
        <div
          className="h-full rounded-full bg-primary transition-[width] duration-1000 ease-linear motion-reduce:transition-none forced-colors:bg-[Highlight]"
          style={{ width: `${share * 100}%` }}
        />
      </div>
      {progress && (
        <p className="mt-2 font-medium">
          {time}.{late && <span className="font-normal text-muted-foreground"> {TELLS_YOU}</span>}
        </p>
      )}
      <ol className="mt-4 space-y-2 text-sm">
        {STEPS.map((step, i) => (
          <li key={step} aria-current={i === at ? "step" : undefined} className={cn("flex items-center gap-2.5", i === at ? "font-semibold" : "text-muted-foreground")}>
            <span
              aria-hidden="true"
              className={cn(
                "flex h-5 w-5 shrink-0 items-center justify-center rounded-full border-2",
                i < at ? "border-primary bg-primary text-primary-foreground" : i === at ? "border-primary" : "border-muted-foreground/50",
              )}
            >
              {i < at ? <Check className="h-3.5 w-3.5" strokeWidth={3} /> : i === at && <span className="h-2 w-2 rounded-full bg-primary forced-colors:bg-[Highlight]" />}
            </span>
            {names[step]}
            {i < at && <span className="sr-only">: done</span>}
          </li>
        ))}
      </ol>
    </div>
  );
}
