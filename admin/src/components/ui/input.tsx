import * as React from "react";

import { cn } from "@/lib/utils";

/** The field of the pages that are not rebuilt yet, in the look of src/design. */
export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(function Input(
  { className, ...props },
  ref,
) {
  return <input ref={ref} className={cn("inp", className)} {...props} />;
});
