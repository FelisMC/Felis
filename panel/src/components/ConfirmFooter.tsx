import { Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { DialogFooter } from "@/components/ui/dialog";

interface Props {
  onCancel: () => void;
  onConfirm: () => void;
  disabled?: boolean;
  loading?: boolean;
  cancelLabel: string;
  confirmLabel: string;
  confirmVariant?: "destructive" | "default" | "outline";
  /** Additional content rendered between the message and buttons */
  children?: React.ReactNode;
  className?: string;
}

export function ConfirmFooter({
  onCancel,
  onConfirm,
  disabled,
  loading,
  cancelLabel,
  confirmLabel,
  confirmVariant = "destructive",
  children,
  className,
}: Props) {
  return (
    <DialogFooter className={className}>
      {children}
      {/* Cancelling stays possible whenever nothing is in flight, even while the confirm is not allowed. */}
      <Button variant="outline" onClick={onCancel} disabled={loading}>
        {cancelLabel}
      </Button>
      <Button variant={confirmVariant} onClick={onConfirm} disabled={disabled || loading}>
        {loading && <Loader2 className="h-4 w-4 animate-spin" />}
        {confirmLabel}
      </Button>
    </DialogFooter>
  );
}
