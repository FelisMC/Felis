import { useEffect, useState } from "react";
import { AlertTriangle, Loader2, Plus, RefreshCw, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EditConflict } from "@/components/EditConflict";
import { PageHeader } from "@/components/PageHeader";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter } from "@/components/ui/card";
import { api, errorCode, humanizeError } from "@/lib/api";
import {
  LITTLESKIN,
  countEnabledAuthItems,
  emptyCustomSource,
  fromUnifiedAuthItems,
  hasLittleSkin,
  isAuthSourcesConfigValid,
  isValidCustomSource,
  moveAuthItem,
  retiredForSource,
  toUnifiedAuthItems,
  wireCustomSources,
  type SourceDraft,
  type UnifiedAuthItem,
} from "@/lib/authSources";
import { useAsync, useUnsavedGuard, type ActionMessage } from "@/lib/hooks";
import type { AuthSourceConfig, AuthSourcesSettings, MojangAuthSourceConfig, RetiredAuthSource } from "@/lib/types";
import { cn } from "@/lib/utils";
import { CustomSourceCard, MojangSourceCard } from "./auth-sources/AuthSourceCards";

type Draft = {
  mojang: MojangAuthSourceConfig;
  items: UnifiedAuthItem[];
  retired: RetiredAuthSource[];
  revision: string;
  managed: boolean;
  original: string;
  /** The server refused a save of this draft because other sources were stored after it was loaded. */
  refused: boolean;
};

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
    refused: false,
  };
}

/** storeSources returns the stored sources, or null when other ones were stored after revision was read. */
async function storeSources(mojang: MojangAuthSourceConfig, sources: AuthSourceConfig[], revision: string) {
  try {
    return await api.setAuthSources(mojang, sources, revision);
  } catch (error) {
    if (errorCode(error) !== "auth_sources_changed") throw error;
    const stored = await api.getAuthSources();
    return draftSignature(stored.mojang, stored.sources) === draftSignature(mojang, sources) ? stored : null;
  }
}

export function AuthSourcesPage() {
  const { t } = useTranslation("authSources");
  const query = useAsync(api.getAuthSources, []);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [saving, setSaving] = useState(false);
  const [testingIndex, setTestingIndex] = useState<number | null>(null);
  const [checks, setChecks] = useState<Record<number, ActionMessage>>({});
  const [message, setMessage] = useState<ActionMessage | null>(null);
  const [deletingIndex, setDeletingIndex] = useState<number | null>(null);
  const [confirmDisableAll, setConfirmDisableAll] = useState(false);

  const currentParts = draft ? fromUnifiedAuthItems(draft.items) : null;
  const dirty =
    draft !== null &&
    currentParts !== null &&
    draftSignature(currentParts.mojang, currentParts.sources) !== draft.original;
  const conflict = dirty && draft?.refused === true;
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

  function addSource(source: AuthSourceConfig) {
    if (!draft) return;
    editItems([...draft.items, { kind: "custom", source: { ...source, expanded: true } }]);
  }

  function discard() {
    if (!draft) return;
    const saved = JSON.parse(draft.original) as { mojang: MojangAuthSourceConfig; sources: AuthSourceConfig[] };
    setDraft(loadedDraft({ ...draft, mojang: saved.mojang, sources: saved.sources }, draft.items));
    setChecks({});
    setMessage(null);
    if (conflict) query.reload();
  }

  // During a conflict a save replaces the sources stored meanwhile.
  async function commitSave() {
    if (!draft || !currentParts || !dirty || !valid || busy) return;
    setSaving(true);
    setMessage(null);
    try {
      const revision = conflict ? (await api.getAuthSources()).revision : draft.revision;
      const saved = await storeSources(currentParts.mojang, wireCustomSources(currentParts.sources), revision);
      if (!saved) {
        setDraft((current) => current && { ...current, refused: true });
        return;
      }
      setDraft((current) => loadedDraft(saved, current?.items));
      setMessage({ kind: "success", text: t("saved") });
    } catch (error) {
      setMessage({ kind: "error", text: humanizeError(error) });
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

  function footerStatusText() {
    if (draft) {
      if (dirty) return t("unsaved");
      return t(draft.managed ? "active" : "defaults");
    }
    return query.loading ? t("loading") : "";
  }

  return (
    <div className="space-y-6">
      <PageHeader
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
            {currentParts && !hasLittleSkin(currentParts.sources) && (
              <Button variant="outline" size="sm" disabled={busy || customCount >= 32} onClick={() => addSource(LITTLESKIN)}>
                <Plus />
                {t("add_littleskin")}
              </Button>
            )}
            <Button size="sm" disabled={!draft || busy || customCount >= 32} onClick={() => addSource(emptyCustomSource())}>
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
      {conflict && (
        <EditConflict
          title={t("conflict_title")}
          body={t("conflict_body")}
          busy={busy}
          valid={valid}
          onLoadLatest={discard}
          onOverwrite={requestSave}
        />
      )}
      {message && <MessageLine kind={message.kind} message={message.text} />}
      {draft && !valid && <InlineError message={t("invalid")} />}

      <Card>
        <CardFooter className="border-t-0">
          <p className="text-xs text-muted-foreground">
            {footerStatusText()}
          </p>
          <div className="flex gap-2">
            {dirty && (
              <Button variant="outline" disabled={busy} onClick={discard}>
                {t("discard")}
              </Button>
            )}
            <Button disabled={!dirty || !valid || busy || conflict} onClick={requestSave}>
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
    </div>
  );
}
