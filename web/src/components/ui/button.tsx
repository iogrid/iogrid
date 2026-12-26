import * as React from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

/**
 * Variants reference iogrid design-tokens (primary / border / muted /
 * ring / destructive) defined in `src/styles/design-tokens.css`, not
 * the legacy zinc-* palette. Dark mode + future palette tweaks now
 * propagate without per-call-site edits.
 *
 * - default — primary accent CTA. Use sparingly (≤1 per surface).
 * - secondary — neutral, bordered. Pairs with default in CTA rows.
 * - outline — same shape as secondary but transparent fill.
 * - ghost — text-only affordance for toolbar/row actions.
 * - destructive — irreversible mutations (delete, revoke, wipe).
 * - link — inline anchor styling.
 */
const buttonVariants = cva(
  // Where the browser paints with a few colours of its own, only a border makes it a button.
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-full font-display text-sm font-semibold transition-colors forced-colors:border focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:pointer-events-none disabled:opacity-50",
  {
    variants: {
      variant: {
        default: "bg-primary text-primary-foreground hover:bg-primary/90",
        secondary:
          "border border-input bg-background text-foreground hover:bg-muted hover:border-foreground/40",
        outline:
          "border border-input bg-transparent text-foreground hover:bg-muted",
        ghost: "text-foreground hover:bg-muted",
        // Darker than the token, on which white text has too little contrast (3.9 of 4.5).
        destructive: "bg-red-700 text-white hover:bg-red-800",
        link: "text-primary underline underline-offset-4 hover:underline forced-colors:border-0",
      },
      size: {
        default: "h-10 px-4 py-2",
        sm: "h-9 px-3 text-xs",
        lg: "h-11 px-6 text-sm",
        icon: "h-9 w-9 p-0",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

export interface ButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {
  asChild?: boolean;
}

const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, asChild = false, ...props }, ref) => {
    const Comp = asChild ? Slot : "button";
    return (
      <Comp
        className={cn(buttonVariants({ variant, size, className }))}
        ref={ref}
        {...props}
      />
    );
  },
);
Button.displayName = "Button";

export { Button, buttonVariants };
