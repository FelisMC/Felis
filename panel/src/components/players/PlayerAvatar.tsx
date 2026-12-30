import { useState } from "react";
import { User } from "lucide-react";
import { playerAvatarURL } from "@/lib/api";
import { useConfig } from "@/lib/hooks";
import { cn } from "@/lib/utils";

/** Decorative, so it always stands next to the player's name. */
export function PlayerAvatar({ uuid, className }: { uuid?: string; className?: string }) {
  const config = useConfig();
  const [missing, setMissing] = useState<string>();
  const box = cn("h-6 w-6 shrink-0 rounded-[4px] bg-muted", className);
  if (!config || !uuid || missing === uuid) {
    return (
      <span className={cn(box, "inline-flex items-center justify-center text-muted-foreground/60")} aria-hidden="true">
        <User className="h-[62%] w-[62%]" />
      </span>
    );
  }
  return (
    <img
      src={playerAvatarURL(config.apiBase, uuid)}
      alt=""
      loading="lazy"
      className={cn(box, "[image-rendering:pixelated]")}
      onError={() => setMissing(uuid)}
    />
  );
}
