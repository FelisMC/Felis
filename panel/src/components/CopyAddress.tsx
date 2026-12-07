import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

const FEEDBACK_MS = 2000;

// Minecraft addresses are plain text; select them when clipboard access fails.
export function CopyAddress({ address, className }: { address: string; className?: string }) {
  const { t } = useTranslation("common");
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const textRef = useRef<HTMLElement>(null);
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  if (!address) return null;

  function selectText() {
    const node = textRef.current;
    const selection = window.getSelection();
    if (!node || !selection) return;
    const range = document.createRange();
    range.selectNodeContents(node);
    selection.removeAllRanges();
    selection.addRange(range);
  }

  async function copy() {
    window.clearTimeout(timer.current);
    try {
      // Without a clipboard (an insecure origin) this throws, and lands below too.
      await navigator.clipboard.writeText(address);
      setState("copied");
    } catch {
      selectText();
      setState("failed");
    }
    timer.current = window.setTimeout(() => setState("idle"), FEEDBACK_MS);
  }

  let feedback = "";
  if (state === "copied") {
    feedback = t("address_copied");
  } else if (state === "failed") {
    feedback = t("address_copy_failed");
  }

  // After a refused copy the whole address shows, selected, with the hint on its
  // own line; truncated, the selection would hide what the menu is about to copy.
  const failed = state === "failed";
  return (
    <span
      className={cn(
        "inline-flex min-w-0 max-w-full flex-wrap items-center gap-x-1 text-xs",
        className,
      )}
    >
      <code
        ref={textRef}
        className={cn(
          "min-w-0 select-all font-mono text-muted-foreground",
          failed ? "break-all" : "truncate",
        )}
        title={address}
      >
        {address}
      </code>
      <button
        type="button"
        onClick={() => void copy()}
        aria-label={t("copy_address", { address })}
        title={t("copy_address", { address })}
        className={cn(
          "inline-flex h-5 w-5 shrink-0 items-center justify-center rounded border border-transparent text-muted-foreground/55",
          "transition-[color,background-color,transform] duration-150 ease-out",
          "hover:bg-accent hover:text-foreground active:scale-90 group-hover:text-muted-foreground",
          "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        )}
      >
        {state === "copied" ? (
          <Check className="h-3 w-3 animate-check-pop text-emerald-500" />
        ) : (
          <Copy className="h-3 w-3" />
        )}
      </button>
      <span
        role="status"
        className={cn(
          "shrink-0",
          feedback && "animate-fade-in",
          failed ? "basis-full" : "whitespace-nowrap",
          state === "copied" ? "text-emerald-600 dark:text-emerald-400" : "text-muted-foreground",
        )}
      >
        {feedback}
      </span>
    </span>
  );
}
