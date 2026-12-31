import { Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { CopyAddress } from "@/components/CopyAddress";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { ServerExtraPort } from "@/lib/types";
import { MAX_EXTRA_PORTS, type ExtraPortDraft } from "./config.utils";

interface ExtraPortListProps {
  /** `${id}-hint` names the element that explains the ports. */
  id: string;
  /** null while the stored ports are unknown. */
  ports: ExtraPortDraft[] | null;
  invalid: boolean;
  disabled: boolean;
  /** The ports in force, with the external ones the platform picked. */
  allocated?: ServerExtraPort[];
  onChange: (ports: ExtraPortDraft[]) => void;
}

export function ExtraPortList({ id, ports, invalid, disabled, allocated, onChange }: ExtraPortListProps) {
  const { t } = useTranslation("servers");
  const drafts = ports ?? [];

  function change(index: number, part: Partial<ExtraPortDraft>) {
    onChange(drafts.map((item, at) => (at === index ? { ...item, ...part } : item)));
  }

  return (
    <fieldset disabled={disabled} className="min-w-0 space-y-3">
      {drafts.map((entry, index) => {
        const live = allocated?.find((port) => port.protocol === entry.protocol && String(port.port) === entry.port);
        return (
          <div key={index} className="grid min-w-0 gap-2 sm:grid-cols-[8rem_10rem_minmax(0,1fr)_auto] sm:items-end">
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-protocol-${index}`} className="block text-xs">{t("extra_ports_protocol", { number: index + 1 })}</Label>
              <Select value={entry.protocol} disabled={disabled} onValueChange={(value) => change(index, { protocol: value as ServerExtraPort["protocol"] })}>
                <SelectTrigger id={`${id}-protocol-${index}`} aria-describedby={`${id}-hint`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="TCP">TCP</SelectItem>
                  <SelectItem value="UDP">UDP</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="min-w-0 space-y-1">
              <Label htmlFor={`${id}-port-${index}`} className="block text-xs">{t("extra_ports_internal", { number: index + 1 })}</Label>
              <Input
                id={`${id}-port-${index}`}
                type="number"
                inputMode="numeric"
                min={1}
                max={65535}
                step={1}
                value={entry.port}
                aria-invalid={invalid}
                aria-describedby={`${id}-hint${invalid ? ` ${id}-error` : ""}`}
                onChange={(e) => change(index, { port: e.target.value })}
              />
            </div>
            <div className="min-w-0 pb-2 text-xs text-muted-foreground">
              {live?.address ? (
                <CopyAddress address={live.address} />
              ) : (
                live?.nodePort !== undefined && t("extra_ports_external", { port: live.nodePort })
              )}
            </div>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={t("extra_ports_remove", { number: index + 1 })}
              onClick={() => onChange(drafts.filter((_, at) => at !== index))}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        );
      })}
      <div className="flex flex-wrap items-center gap-3">
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={!ports || ports.length >= MAX_EXTRA_PORTS}
          onClick={() => onChange([...drafts, { protocol: "TCP", port: "" }])}
        >
          <Plus className="h-4 w-4" />
          {t("extra_ports_add")}
        </Button>
        <span className="text-xs text-muted-foreground">{t("extra_ports_count", { count: drafts.length, max: MAX_EXTRA_PORTS })}</span>
      </div>
      {invalid && <p id={`${id}-error`} className="text-xs text-destructive">{t("extra_ports_invalid")}</p>}
    </fieldset>
  );
}
