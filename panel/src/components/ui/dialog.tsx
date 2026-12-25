import { useRef, type ComponentProps } from "react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

export const Dialog = DialogPrimitive.Root;
export const DialogTrigger = DialogPrimitive.Trigger;

export function DialogOverlay({ className, ...props }: ComponentProps<typeof DialogPrimitive.Overlay>) {
  return (
    <DialogPrimitive.Overlay
      className={cn(
        "fixed inset-0 z-50 bg-black/55 backdrop-blur-xs duration-200 ease-out",
        "data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:duration-150",
        "data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0",
        className,
      )}
      {...props}
    />
  );
}

const DIALOG_SIZE_CLASS = {
  md: "max-w-lg",
  lg: "sm:max-w-lg",
  xl: "sm:max-w-xl",
  "2xl": "sm:max-w-2xl",
} as const;

interface DialogContentProps extends ComponentProps<typeof DialogPrimitive.Content> {
  /** Hide the corner close button while a dialog must not be dismissed; pair it with an onOpenChange guard. */
  hideClose?: boolean;
  size?: keyof typeof DIALOG_SIZE_CLASS;
  scrollable?: boolean;
}

export function DialogContent({
  className,
  children,
  hideClose,
  size = "md",
  scrollable = false,
  onInput,
  onInteractOutside,
  ...props
}: DialogContentProps) {
  const { t } = useTranslation("common");
  const edited = useRef<HTMLElement | null>(null);
  return (
    <DialogPrimitive.Portal>
      <DialogOverlay />
      <DialogPrimitive.Content
        className={cn(
          "fixed left-1/2 top-1/2 z-50 grid w-[calc(100%-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4",
          "rounded-xl border border-border bg-card p-5 shadow-2xl duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]",
          "data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:duration-150",
          "data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95",
          "data-[state=closed]:slide-out-to-bottom-[2%] data-[state=open]:slide-in-from-bottom-[3%]",
          DIALOG_SIZE_CLASS[size],
          scrollable && "max-h-[90dvh] overflow-y-auto",
          className,
        )}
        onInput={(e) => {
          edited.current = e.currentTarget;
          onInput?.(e);
        }}
        onInteractOutside={(e) => {
          // Typed text survives a click beside the dialog; a reopened dialog has a new element.
          if (edited.current?.isConnected) e.preventDefault();
          onInteractOutside?.(e);
        }}
        {...props}
      >
        {children}
        {!hideClose && (
          <DialogPrimitive.Close
            className={cn(
              "absolute right-3.5 top-3.5 inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground",
              "transition-[color,background-color,scale] duration-150 hover:bg-accent hover:text-foreground",
              "active:scale-95 focus:outline-hidden focus:ring-2 focus:ring-ring/40 disabled:pointer-events-none",
            )}
          >
            <X className="h-4 w-4" />
            <span className="sr-only">{t("close_sr")}</span>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Content>
    </DialogPrimitive.Portal>
  );
}

export function DialogHeader({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      className={cn("flex flex-col space-y-1 pr-6 text-left", className)}
      {...props}
    />
  );
}

export function DialogFooter({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      className={cn(
        "flex flex-col-reverse gap-2 pt-1 sm:flex-row sm:justify-end",
        className,
      )}
      {...props}
    />
  );
}

export function DialogTitle({ className, ...props }: ComponentProps<typeof DialogPrimitive.Title>) {
  return (
    <DialogPrimitive.Title
      className={cn("text-[15px] font-semibold leading-snug tracking-tight", className)}
      {...props}
    />
  );
}

export function DialogDescription({ className, ...props }: ComponentProps<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      className={cn("text-xs leading-relaxed text-muted-foreground", className)}
      {...props}
    />
  );
}
