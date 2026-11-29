import { useEffect, useState } from "react";
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronRight,
  Loader2,
  Plus,
  RefreshCw,
  Save,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { PageHeader } from "@/components/PageHeader";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { api, humanizeError } from "@/lib/api";
import {
  countEnabledAuthItems,
  emptyCustomSource,
  fromUnifiedAuthItems,
  isAuthSourcesConfigValid,
  isValidCustomSource,
  moveAuthItem,
  retiredForSource,
  toUnifiedAuthItems,
  wireCustomSources,
  type SourceDraft,
  type UnifiedAuthItem,
} from "@/lib/authSources";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import type { AuthSourceConfig, AuthSourcesSettings, MojangAuthSourceConfig, RetiredAuthSource } from "@/lib/types";
import { cn } from "@/lib/utils";

type Draft = {
  mojang: MojangAuthSourceConfig;
  items: UnifiedAuthItem[];
  retired: RetiredAuthSource[];
  revision: string;
  managed: boolean;
  original: string;
};

type CheckStatus = { kind: "success" | "error"; text: string };

const MOJANG_HAS_JOINED_URL = "https://sessionserver.mojang.com/session/minecraft/hasJoined";

const LOADING_ITEMS: UnifiedAuthItem[] = [
  { kind: "mojang", enabled: false },
  { kind: "custom", source: emptyCustomSource() },
];

function draftSignature(mojang: MojangAuthSourceConfig, sources: readonly SourceDraft[]): string {
  return JSON.stringify({ mojang, sources: wireCustomSources(sources) });
}

function loadedDraft(settings: AuthSourcesSettings, previousItems: readonly UnifiedAuthItem[] = []): Draft {
  const prevCustom = fromUnifiedAuthItems(previousItems).sources;
  const sources: SourceDraft[] = settings.sources.map((source) => ({
    ...source,
    locked: true,
    expanded: prevCustom.find((s) => s.tag === source.tag)?.expanded ?? false,
  }));
  return {
    mojang: settings.mojang,
    items: toUnifiedAuthItems(settings.mojang, sources),
    retired: settings.retired,
    revision: settings.revision,
    managed: settings.managed,
    original: draftSignature(settings.mojang, settings.sources),
  };
}

function MojangSourceCard({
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
            className="h-auto w-full justify-start gap-2 whitespace-normal border-0 bg-transparent p-0 text-left text-sm font-semibold text-foreground hover:border-0 hover:bg-transparent active:scale-100"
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
      <CardContent id="source-fields-mojang" hidden={!expanded} className="space-y-2 text-xs leading-relaxed text-muted-foreground">
        <p>{t("builtin_hint")}</p>
        <p className="flex flex-wrap items-baseline gap-2">
          <span className="font-medium text-foreground">{t("url")}</span>
          <code className="break-all font-mono text-[11px] text-muted-foreground">{MOJANG_HAS_JOINED_URL}</code>
        </p>
      </CardContent>
    </Card>
  );
}

function CustomSourceCard({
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
            className="h-auto w-full justify-start gap-2 whitespace-normal border-0 bg-transparent p-0 text-left text-sm font-semibold text-foreground hover:border-0 hover:bg-transparent active:scale-100"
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
            {retired && retired.url !== source.url ? (
              <InlineError message={t("tag_retired", { url: retired.url })} />
            ) : (
              <p className="text-xs text-muted-foreground">
                {t(locked ? "tag_locked" : retired ? "tag_restore" : "tag_hint")}
              </p>
            )}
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

export function AuthSourcesPage() {
  const { t } = useTranslation("authSources");
  const query = useAsync(api.getAuthSources, []);
  const reauth = useReauth();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [saving, setSaving] = useState(false);
  const [testingIndex, setTestingIndex] = useState<number | null>(null);
  const [checks, setChecks] = useState<Record<number, CheckStatus>>({});
  const [message, setMessage] = useState<CheckStatus | null>(null);
  const [deletingIndex, setDeletingIndex] = useState<number | null>(null);
  const [confirmDisableAll, setConfirmDisableAll] = useState(false);

  const currentParts = draft ? fromUnifiedAuthItems(draft.items) : null;
  const dirty =
    draft !== null &&
    currentParts !== null &&
    draftSignature(currentParts.mojang, currentParts.sources) !== draft.original;
  useUnsavedGuard(dirty);

  useEffect(() => {
    if (!query.data) return;
    setDraft((current) => {
      if (current) {
        const parts = fromUnifiedAuthItems(current.items);
        if (draftSignature(parts.mojang, parts.sources) !== current.original) return current;
      }
      return loadedDraft(query.data!, current?.items);
    });
  }, [query.data]);

  const busy = saving || testingIndex !== null || query.loading;
  const valid =
    draft !== null &&
    currentParts !== null &&
    isAuthSourcesConfigValid(currentParts.mojang, currentParts.sources, draft.retired);
  const enabledCount = draft ? countEnabledAuthItems(draft.items) : 1;

  function editItems(items: UnifiedAuthItem[]) {
    const next = fromUnifiedAuthItems(items);
    setDraft((current) => current && { ...current, mojang: next.mojang, items });
    setChecks({});
    setMessage(null);
  }

  function discard() {
    if (!draft) return;
    const saved = JSON.parse(draft.original) as { mojang: MojangAuthSourceConfig; sources: AuthSourceConfig[] };
    setDraft(loadedDraft({ ...draft, mojang: saved.mojang, sources: saved.sources }, draft.items));
    setChecks({});
    setMessage(null);
  }

  async function commitSave() {
    if (!draft || !currentParts || !dirty || !valid || busy) return;
    setSaving(true);
    setMessage(null);
    try {
      const saved = await reauth.guard(() =>
        api.setAuthSources(currentParts.mojang, wireCustomSources(currentParts.sources), draft.revision),
      );
      setDraft((current) => loadedDraft(saved, current?.items));
      setMessage({ kind: "success", text: t("saved") });
    } catch (error) {
      if (!isReauthCancelled(error)) setMessage({ kind: "error", text: humanizeError(error) });
    } finally {
      setSaving(false);
    }
  }

  function requestSave() {
    if (!draft || !dirty || !valid || busy) return;
    if (enabledCount === 0) {
      setConfirmDisableAll(true);
      return;
    }
    void commitSave();
  }

  async function testSource(index: number) {
    if (!draft || busy) return;
    const item = draft.items[index];
    if (!item || item.kind !== "custom" || !isValidCustomSource(item.source)) return;
    setTestingIndex(index);
    try {
      const [wire] = wireCustomSources([item.source]);
      const result = await api.testAuthSource(wire);
      setChecks((current) => ({
        ...current,
        [index]: {
          kind: result.ok ? "success" : "error",
          text: result.ok ? t("test_ok", { ms: result.elapsed_ms }) : t("test_status", { status: result.status }),
        },
      }));
    } catch (error) {
      setChecks((current) => ({ ...current, [index]: { kind: "error", text: humanizeError(error) } }));
    } finally {
      setTestingIndex(null);
    }
  }

  const displayedItems = draft ? draft.items : LOADING_ITEMS;
  const deletingItem = deletingIndex !== null && draft ? draft.items[deletingIndex] : undefined;
  const deletingTag = deletingItem?.kind === "custom" ? deletingItem.source.tag : "";
  const customCount = currentParts?.sources.length ?? 0;
  let customCursor = 0;

  return (
    <div className="space-y-6">
      <PageHeader
        icon={ShieldCheck}
        title={t("title")}
        subtitle={t("subtitle")}
        actions={
          <>
            <Button
              variant="outline"
              size="sm"
              disabled={!draft || dirty || busy || query.loading}
              onClick={query.reload}
            >
              <RefreshCw className={cn(query.loading && "animate-spin")} />
              {t("reload")}
            </Button>
            <Button
              size="sm"
              disabled={!draft || busy || customCount >= 32}
              onClick={() =>
                draft && editItems([...draft.items, { kind: "custom", source: { ...emptyCustomSource(), expanded: true } }])
              }
            >
              <Plus />
              {t("add")}
            </Button>
          </>
        }
      />

      <div>
        <h2 className="text-sm font-semibold">{t("custom_title")}</h2>
        <p className="mt-1 text-xs text-muted-foreground">{t("priority_hint")}</p>
      </div>

      {query.loading && (
        <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />
          {t("loading")}
        </p>
      )}
      {query.error != null && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/30 bg-destructive/5 p-3">
          <InlineError message={humanizeError(query.error)} />
          <Button variant="outline" size="sm" disabled={dirty || busy} onClick={query.reload}>
            {t("common:try_again")}
          </Button>
        </div>
      )}

      <div aria-busy={query.loading} className="space-y-4">
        {displayedItems.map((item, index) => {
          if (item.kind === "mojang") {
            return (
              <MojangSourceCard
                key="mojang"
                index={index}
                total={displayedItems.length}
                enabled={item.enabled}
                ready={draft !== null}
                busy={busy}
                onToggle={(enabled) =>
                  draft && editItems(draft.items.map((entry, i) => (i === index ? { kind: "mojang", enabled } : entry)))
                }
                onMove={(offset) => draft && editItems(moveAuthItem(draft.items, index, offset))}
              />
            );
          }

          const fieldIndex = customCursor++;
          const retired = draft ? retiredForSource(item.source, draft.retired) : undefined;
          return (
            <CustomSourceCard
              key={item.source.locked ? `locked-${item.source.tag}` : `draft-${index}`}
              index={index}
              total={displayedItems.length}
              fieldIndex={fieldIndex}
              source={item.source}
              retired={retired}
              ready={draft !== null}
              busy={busy}
              testing={testingIndex === index}
              check={checks[index]}
              onToggleExpand={() =>
                setDraft(
                  (current) =>
                    current && {
                      ...current,
                      items: current.items.map((entry, i) =>
                        i === index && entry.kind === "custom"
                          ? { kind: "custom", source: { ...entry.source, expanded: !(entry.source.expanded === true) } }
                          : entry,
                      ),
                    },
                )
              }
              onChange={(patch) =>
                draft &&
                editItems(
                  draft.items.map((entry, i) =>
                    i === index && entry.kind === "custom"
                      ? { kind: "custom", source: { ...entry.source, ...patch } }
                      : entry,
                  ),
                )
              }
              onMove={(offset) => draft && editItems(moveAuthItem(draft.items, index, offset))}
              onDelete={() => setDeletingIndex(index)}
              onRemove={() => draft && editItems(draft.items.filter((_, i) => i !== index))}
              onTest={() => void testSource(index)}
            />
          );
        })}

        {draft !== null && customCount === 0 && (
          <Card className="border-dashed">
            <CardContent className="py-6 text-center text-xs text-muted-foreground">{t("empty")}</CardContent>
          </Card>
        )}
      </div>

      {draft !== null && enabledCount === 0 && (
        <div
          role="alert"
          className="flex items-start gap-2.5 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-900 dark:text-amber-200"
        >
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          <p className="leading-relaxed">{t("all_disabled_warning")}</p>
        </div>
      )}

      <p className="text-xs leading-relaxed text-muted-foreground">{t("disable_hint")}</p>
      {message && <MessageLine kind={message.kind} message={message.text} />}
      {draft && !valid && <InlineError message={t("invalid")} />}

      <Card>
        <CardFooter className="border-t-0">
          <p className="text-xs text-muted-foreground">
            {draft ? t(dirty ? "unsaved" : draft.managed ? "active" : "defaults") : query.loading ? t("loading") : ""}
          </p>
          <div className="flex gap-2">
            {dirty && (
              <Button variant="outline" disabled={busy} onClick={discard}>
                {t("discard")}
              </Button>
            )}
            <Button disabled={!dirty || !valid || busy} onClick={requestSave}>
              {saving ? <Loader2 className="animate-spin" /> : <Save />}
              {t(saving ? "saving" : "save")}
            </Button>
          </div>
        </CardFooter>
      </Card>

      <ConfirmDialog
        open={deletingIndex !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingIndex(null);
        }}
        title={t("delete_title", { name: deletingTag })}
        description={t("delete_confirm", { name: deletingTag })}
        confirmLabel={t("delete_action")}
        confirmVariant="destructive"
        onConfirm={async () => {
          if (draft && deletingIndex !== null) editItems(draft.items.filter((_, i) => i !== deletingIndex));
          setDeletingIndex(null);
        }}
      />

      <ConfirmDialog
        open={confirmDisableAll}
        onOpenChange={setConfirmDisableAll}
        title={t("disable_all_title")}
        description={t("disable_all_desc")}
        confirmLabel={t("disable_all_confirm")}
        confirmVariant="destructive"
        onConfirm={async () => {
          setConfirmDisableAll(false);
          await commitSave();
        }}
      />

      {reauth.dialog}
    </div>
  );
}
