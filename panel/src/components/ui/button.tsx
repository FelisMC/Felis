import type { ComponentProps } from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { Loader2 } from "lucide-react";
import { cn } from "@/lib/utils";

const buttonVariants = cva(
  [
    "inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-md text-xs font-medium",
    "ring-offset-background transition-[color,background-color,border-color,box-shadow,scale] duration-150 ease-out",
    "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40 focus-visible:ring-offset-1",
    "disabled:pointer-events-none disabled:opacity-45 [&_svg]:size-3.5 [&_svg]:shrink-0",
  ].join(" "),
  {
    variants: {
      variant: {
        default:
          "bg-primary text-primary-foreground shadow-xs hover:bg-primary/90 active:scale-[0.97] active:duration-75",
        destructive:
          "bg-red-600 text-white shadow-xs hover:bg-red-700 active:scale-[0.97] active:duration-75 dark:bg-red-600 dark:hover:bg-red-500",
        outline: [
          "border border-border bg-card text-foreground shadow-[0_1px_1px_rgba(0,0,0,0.03)]",
          "hover:border-muted-foreground/30 hover:bg-accent/70 active:scale-[0.97] active:duration-75 dark:shadow-none",
        ].join(" "),
        ghost:
          "border border-transparent bg-transparent text-muted-foreground hover:border-border/80 hover:bg-accent hover:text-foreground active:scale-[0.97] active:duration-75",
        link: "text-primary underline-offset-4 hover:underline bg-transparent",
      },
      size: {
        default: "h-8 px-3 text-[12.5px]",
        sm: "h-7 rounded-md px-2.5 text-xs",
        lg: "h-9 rounded-md px-4 text-[13px]",
        icon: "h-8 w-8",
        "icon-sm": "h-7 w-7 p-0",
      },
    },
    defaultVariants: { variant: "default", size: "default" },
  },
);

interface ButtonProps extends ComponentProps<"button">, VariantProps<typeof buttonVariants> {
  asChild?: boolean;
  loading?: boolean;
}

export function Button({
  className,
  variant,
  size,
  asChild = false,
  loading = false,
  type = "button",
  disabled,
  children,
  ...props
}: ButtonProps) {
  const classes = cn(buttonVariants({ variant, size, className }));
  if (asChild) {
    return (
      <Slot className={classes} {...props}>
        {children}
      </Slot>
    );
  }
  return (
    <button className={classes} type={type} disabled={disabled || loading} {...props}>
      {loading && <Loader2 className="animate-spin" aria-hidden="true" />}
      {children}
    </button>
  );
}
