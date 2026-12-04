import { useState } from "react";
import { ArrowDown, ArrowUp, Check, ChevronRight, Loader2, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { isValidCustomSource, type SourceDraft } from "@/lib/authSources";
import type { AuthSourceConfig, RetiredAuthSource } from "@/lib/types";
import { cn } from "@/lib/utils";

export type CheckStatus = { kind: "success" | "error"; text: string };

export function MojangSourceCard({
  index,
  total,
  enabled,
  ready,
  busy,
  onToggle,
  onMove,
}: {
  index: number;
  total: number;
  enabled: boolean;
  ready: boolean;
  busy: boolean;
  onToggle: (next: boolean) => void;
  onMove: (offset: number) => void;
}) {
  const { t } = useTranslation("authSources");
  const [expanded, setExpanded] = useState(false);
  return (
    <Card className="overflow-hidden">
      <CardHeader className={cn("flex-row flex-wrap items-center justify-between gap-3", !expanded && "border-b-0")}>
        <CardTitle className="min-w-0 flex-1">
          <Button
            variant="ghost"
            className={[
              "h-auto w-full justify-start gap-2 whitespace-normal border-0 bg-transparent p-0",
              "text-left text-sm font-semibold text-foreground hover:border-0 hover:bg-transparent active:scale-100",
            ].join(" ")}
            aria-expanded={expanded}
            aria-controls="source-fields-mojang"
            aria-label={t(expanded ? "collapse" : "expand", { name: t("builtin_title") })}
            disabled={!ready}
            onClick={() => setExpanded((open) => !open)}
          >
            <ChevronRight className={cn("transition-transform motion-reduce:transition-none", expanded && "rotate-90")} />
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-xs font-semibold text-primary">
              {index + 1}
            </span>
            <span className="truncate">{t("builtin_title")}</span>
            <Badge variant="muted" className="shrink-0 text-[11px] font-medium">
              {t("builtin_badge")}
            </Badge>
          </Button>
        </CardTitle>
        <div className="flex items-center gap-2">
          <label className="flex cursor-pointer items-center gap-2 text-xs">
            <Switch
              aria-label={t("source_enabled", { name: t("builtin_title") })}
              checked={ready && enabled}
              onCheckedChange={onToggle}
              disabled={!ready || busy}
            />
            {t("enabled")}
          </label>
          <Button
            variant="outline"
            size="icon"
            className="h-8 w-8"
            aria-label={t("move_up_named", { name: t("builtin_title") })}
            disabled={!ready || busy || index === 0}
            onClick={() => onMove(-1)}
          >
            <ArrowUp />
          </Button>
          <Button
            variant="outline"
            size="icon"
            className="h-8 w-8"
            aria-label={t("move_down_named", { name: t("builtin_title") })}
            disabled={!ready || busy || index === total - 1}
            onClick={() => onMove(1)}
          >
            <ArrowDown />
          </Button>
          <Button
            variant="outline"
            size="icon"
            className="h-8 w-8"
            aria-label={t("delete_builtin")}
            title={t("delete_builtin")}
            disabled
          >
            <Trash2 />
          </Button>
        </div>
      </CardHeader>
      <CardContent id="source-fields-mojang" hidden={!expanded} className="text-xs leading-relaxed text-muted-foreground">
        {t("builtin_hint")}
      </CardContent>
    </Card>
  );
}

export function CustomSourceCard({
  index,
  total,
  fieldIndex,
  source,
  retired,
  ready,
  busy,
  testing,
  check,
  onToggleExpand,
  onChange,
  onMove,
  onDelete,
  onRemove,
  onTest,
}: {
  index: number;
  total: number;
  fieldIndex: number;
  source: SourceDraft;
  retired: RetiredAuthSource | undefined;
  ready: boolean;
  busy: boolean;
  testing: boolean;
  check: CheckStatus | undefined;
  onToggleExpand: () => void;
  onChange: (patch: Partial<AuthSourceConfig>) => void;
  onMove: (offset: number) => void;
  onDelete: () => void;
  onRemove: () => void;
  onTest: () => void;
}) {
  const { t } = useTranslation("authSources");
  const locked = source.locked === true;
  const expanded = "expanded" in source ? source.expanded === true : true;
  const displayName = source.tag || t(ready ? "new_source" : "loading");

  return (
    <Card className="overflow-hidden">
      <CardHeader className={cn("flex-row flex-wrap items-center justify-between gap-3", !expanded && "border-b-0")}>
        <CardTitle className="min-w-0 flex-1">
          <Button
            variant="ghost"
            className={[
              "h-auto w-full justify-start gap-2 whitespace-normal border-0 bg-transparent p-0",
              "text-left text-sm font-semibold text-foreground hover:border-0 hover:bg-transparent active:scale-100",
            ].join(" ")}
            aria-expanded={expanded}
            aria-controls={`source-fields-${fieldIndex}`}
            aria-label={t(expanded ? "collapse" : "expand", { name: source.tag || t("new_source") })}
            disabled={!ready}
            onClick={onToggleExpand}
          >
            <ChevronRight className={cn("transition-transform motion-reduce:transition-none", expanded && "rotate-90")} />
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-xs font-semibold text-primary">
              {index + 1}
            </span>
            <span className="break-all">{displayName}</span>
          </Button>
        </CardTitle>
        <div className="flex items-center gap-2">
          <label className="flex cursor-pointer items-center gap-2 text-xs">
            <Switch
              aria-label={t("source_enabled", { name: source.tag || t("new_source") })}
              checked={ready && source.enabled}
              onCheckedChange={(enabled) => onChange({ enabled })}
              disabled={!ready || busy}
            />
            {t("enabled")}
          </label>
          <Button
            variant="outline"
            size="icon"
            className="h-8 w-8"
            aria-label={t("move_up_named", { name: source.tag || t("new_source") })}
            disabled={!ready || busy || index === 0}
            onClick={() => onMove(-1)}
          >
            <ArrowUp />
          </Button>
          <Button
            variant="outline"
            size="icon"
            className="h-8 w-8"
            aria-label={t("move_down_named", { name: source.tag || t("new_source") })}
            disabled={!ready || busy || index === total - 1}
            onClick={() => onMove(1)}
          >
            <ArrowDown />
          </Button>
          {locked ? (
            <Button
              variant="outline"
              size="icon"
              className="h-8 w-8"
              aria-label={t("delete", { name: source.tag })}
              disabled={!ready || busy}
              onClick={onDelete}
            >
              <Trash2 />
            </Button>
          ) : (
            <Button
              variant="outline"
              size="icon"
              className="h-8 w-8"
              aria-label={t("remove")}
              disabled={!ready || busy}
              onClick={onRemove}
            >
              <Trash2 />
            </Button>
          )}
        </div>
      </CardHeader>
      <CardContent id={`source-fields-${fieldIndex}`} hidden={!expanded} className="space-y-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-2">
            <Label htmlFor={`source-tag-${fieldIndex}`}>{t("tag")}</Label>
            <Input
              id={`source-tag-${fieldIndex}`}
              value={source.tag}
              readOnly={locked}
              disabled={!ready || busy}
              placeholder="my-yggdrasil"
              maxLength={128}
              onChange={(e) => onChange({ tag: e.target.value })}
            />
            {(() => {
              if (retired && retired.url !== source.url) {
                return <InlineError message={t("tag_retired", { url: retired.url })} />;
              }
              let hint = t("tag_hint");
              if (locked) {
                hint = t("tag_locked");
              } else if (retired) {
                hint = t("tag_restore");
              }
              return <p className="text-xs text-muted-foreground">{hint}</p>;
            })()}
          </div>
          <div className="space-y-2">
            <Label htmlFor={`source-prefix-${fieldIndex}`}>{t("prefix")}</Label>
            <Input
              id={`source-prefix-${fieldIndex}`}
              value={source.prefix}
              disabled={!ready || busy}
              placeholder="YG"
              maxLength={4}
              onChange={(e) => onChange({ prefix: e.target.value })}
            />
            <p className="text-xs text-muted-foreground">{t("prefix_hint")}</p>
          </div>
        </div>
        <div className="space-y-2">
          <Label htmlFor={`source-url-${fieldIndex}`}>{t("url")}</Label>
          <Input
            id={`source-url-${fieldIndex}`}
            type="url"
            value={source.url}
            disabled={!ready || busy}
            placeholder="https://auth.example.org/api/yggdrasil/sessionserver/session/minecraft/hasJoined"
            onChange={(e) => onChange({ url: e.target.value })}
          />
          <p className="text-xs text-muted-foreground">{t("url_hint")}</p>
        </div>
        <div className="space-y-2">
          <Label htmlFor={`source-api-${fieldIndex}`}>{t("api_url")}</Label>
          <Input
            id={`source-api-${fieldIndex}`}
            type="url"
            value={source.api_url}
            disabled={!ready || busy}
            placeholder="https://auth.example.org/api/yggdrasil"
            onChange={(e) => onChange({ api_url: e.target.value })}
          />
          <p className="text-xs text-muted-foreground">{t("api_hint")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Button
            variant="outline"
            size="sm"
            disabled={!ready || busy || !isValidCustomSource(source)}
            onClick={onTest}
          >
            {testing ? <Loader2 className="animate-spin" /> : <Check />}
            {t(testing ? "testing" : "test")}
          </Button>
          <p className="text-xs text-muted-foreground">{t("test_hint")}</p>
        </div>
        {check && <MessageLine kind={check.kind} message={check.text} />}
      </CardContent>
    </Card>
  );
}

