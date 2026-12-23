import { Boxes, CheckCircle2, CircleSlash, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { WhitelistImage } from "@/lib/types";
import { cn } from "@/lib/utils";
import { sourceLabel } from "./images.utils";

export function ImageRow({ image, onRemove }: { image: WhitelistImage; onRemove: () => void }) {
  const { t } = useTranslation("admin");
  return (
    <div
      className={cn(
        "grid grid-cols-1 md:grid-cols-12 gap-3 items-center px-4 py-2 text-xs transition-colors",
        image.enabled
          ? "hover:bg-accent/40 text-foreground"
          : "bg-muted/10 text-muted-foreground/80 opacity-60 hover:bg-muted/20",
      )}
    >
      <div className="col-span-7 flex items-center gap-2.5 min-w-0 py-1">
        <Boxes className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
        <span className="font-mono font-medium truncate select-all" title={image.image_ref}>
          {image.image_ref}
        </span>
      </div>

      <div className="col-span-2 py-1">
        {image.source ? (
          <Badge variant="outline" className="text-[10px] px-1.5 py-0 font-medium capitalize">
            {sourceLabel(image.source, t)}
          </Badge>
        ) : (
          <span className="text-muted-foreground/60">—</span>
        )}
      </div>

      <div className="col-span-2 md:text-center py-1">
        {image.enabled ? (
          <Badge variant="default" className="text-[10px] px-1.5 py-0 font-semibold">
            <CheckCircle2 className="h-3 w-3 mr-1 shrink-0" /> {t("enabled")}
          </Badge>
        ) : (
          <Badge variant="muted" className="text-[10px] px-1.5 py-0 font-semibold">
            <CircleSlash className="h-3 w-3 mr-1 shrink-0" /> {t("disabled")}
          </Badge>
        )}
      </div>

      <div className="col-span-1 text-right py-1">
        <Button
          variant="ghost"
          size="icon"
          onClick={onRemove}
          className="text-muted-foreground hover:text-destructive hover:bg-destructive/10"
          aria-label={t("delete_image_tooltip")}
          title={t("delete_image_tooltip")}
        >
          <Trash2 />
        </Button>
      </div>
    </div>
  );
}
