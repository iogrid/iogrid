import * as React from "react";

import { cn } from "@/lib/utils";

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: "default" | "outline";
  size?: "default" | "sm";
}

/** The button of the pages that are not rebuilt yet, in the look of src/design. */
export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { className, variant, size: _size, ...props },
  ref,
) {
  return <button ref={ref} className={cn("btn lo", variant === "outline" && "line", className)} {...props} />;
});
