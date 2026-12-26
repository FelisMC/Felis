import { Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useConfirmArmed } from "@/lib/hooks";
import { cn } from "@/lib/utils";

interface Props {
  open: boolean;
  confirming: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  confirmLabel: string;
  cancelLabel: string;
  confirmVariant?: "destructive" | "default";
  size?: "default" | "sm";
  className?: string;
}

export function InlineConfirm({
  open,
  confirming,
  onConfirm,
  onCancel,
  confirmLabel,
  cancelLabel,
  confirmVariant = "destructive",
  size = "sm",
  className,
}: Props) {
  const armed = useConfirmArmed(open);
  if (!open) return null;
  return (
    <div className={cn("animate-pop-in", className)}>
      <Button
        variant="outline"
        size={size}
        onClick={onCancel}
        disabled={confirming}
      >
        {cancelLabel}
      </Button>
      <Button
        variant={confirmVariant}
        size={size}
        onClick={onConfirm}
        disabled={confirming || !armed}
      >
        {confirming ? (
          <Loader2 className="h-4 w-4 animate-spin" />
        ) : (
          confirmLabel
        )}
      </Button>
    </div>
  );
}
