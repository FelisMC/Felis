import { useEffect, useState } from "react";
import { Boxes, DoorOpen, Loader2, Save, Shield, Users } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { MessageLine } from "@/components/MessageLine";
import { EulaCheckbox } from "@/components/SoftwarePicker";
import { api, humanizeError } from "@/lib/api";
import { lobbyEulaRequired, normalizeFeaturesDraft } from "@/lib/capabilities";
import { useFeatures } from "@/lib/features";
import { useAsync } from "@/lib/hooks";
import type { PlatformFeaturesSettings } from "@/lib/types";
import { SetupOptionCard } from "./SetupOptionCard";
import { INITIAL_FEATURES } from "./setupForms.utils";

export function SetupModeForm() {
  const { t } = useTranslation(["auth", "admin"]);
  const { apply } = useFeatures();
  const query = useAsync(api.getFeatures, []);
  const [saved, setSaved] = useState<PlatformFeaturesSettings | null>(null);
  const [draft, setDraft] = useState<PlatformFeaturesSettings>(INITIAL_FEATURES);
  const [lobbyEula, setLobbyEula] = useState(false);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState<{ kind: "success" | "error"; text: string } | null>(null);

  useEffect(() => {
    if (!query.data) return;
    setSaved(query.data);
    setDraft(query.data);
    setLobbyEula(false);
  }, [query.data]);

  const dirty =
    saved !== null &&
    (draft.mode !== saved.mode ||
      draft.useLobby !== saved.useLobby ||
      draft.customImages !== saved.customImages ||
      draft.allowSubmissions !== saved.allowSubmissions);
  const needsLobbyEula = lobbyEulaRequired(saved, draft);
  const eulaBlocked = needsLobbyEula && !lobbyEula;
  const busy = query.loading || saving || !saved;

  function patch(update: Partial<PlatformFeaturesSettings>) {
    setDraft((prev) => normalizeFeaturesDraft({ ...prev, ...update }));
    if (update.useLobby === false) setLobbyEula(false);
    setMessage(null);
  }

  async function save() {
    if (!saved || !dirty || busy || eulaBlocked) return;
    const normalized = normalizeFeaturesDraft(draft);
    setSaving(true);
    setMessage(null);
    try {
      const next = await api.setFeatures({
        mode: normalized.mode,
        useLobby: saved.lobbyAvailable ? normalized.useLobby : false,
        ...(needsLobbyEula ? { acceptLobbyEula: lobbyEula } : {}),
        customImages: normalized.customImages,
        allowSubmissions: normalized.mode === "community" && normalized.customImages ? normalized.allowSubmissions : false,
        syncRequireAccountLink: normalized.mode !== saved.mode,
        revision: saved.revision,
      });
      setSaved(next);
      setDraft(next);
      setLobbyEula(false);
      apply(next);
      setMessage({ kind: "success", text: t("admin:features_saved") });
    } catch (err) {
      setMessage({ kind: "error", text: humanizeError(err) });
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-5">
      {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
      <div role="radiogroup" aria-label={t("admin:features_title")} className="grid gap-3 md:grid-cols-2">
        {(
          [
            { value: "team" as const, icon: Shield },
            { value: "community" as const, icon: Users },
          ] as const
        ).map(({ value, icon }) => (
          <SetupOptionCard
            key={value}
            active={draft.mode === value}
            icon={icon}
            title={t(`admin:features_mode_${value}`)}
            description={t(`admin:features_mode_${value}_hint`)}
            disabled={busy}
            onSelect={() => patch({ mode: value })}
          />
        ))}
      </div>

      <section className="space-y-2.5 border-t border-border/70 pt-3.5">
        <h3 className="text-sm font-medium text-foreground">{t("auth:setup_mode_components_section")}</h3>
        <div className="grid gap-3 md:grid-cols-2">
          <div className="flex items-start justify-between gap-3 rounded-lg border border-border p-3.5">
            <div className="space-y-1">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <DoorOpen className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t("admin:features_lobby_label")}
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {saved?.lobbyAvailable ? t("admin:features_lobby_hint") : t("admin:features_lobby_unavailable")}
              </p>
            </div>
            <Switch
              checked={saved?.lobbyAvailable ? draft.useLobby : false}
              disabled={busy || !saved?.lobbyAvailable}
              onCheckedChange={(checked) => patch({ useLobby: checked })}
              aria-label={t("admin:features_lobby_label")}
            />
          </div>

          <div className="flex items-start justify-between gap-3 rounded-lg border border-border p-3.5">
            <div className="space-y-1">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <Boxes className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t("admin:features_custom_images_label")}
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {t("admin:features_custom_images_hint")}
              </p>
            </div>
            <Switch
              checked={draft.customImages}
              disabled={busy}
              onCheckedChange={(checked) => patch({ customImages: checked })}
              aria-label={t("admin:features_custom_images_label")}
            />
          </div>
        </div>
      </section>

      {needsLobbyEula && (
        <div className="rounded-lg border border-border p-3.5">
          <EulaCheckbox checked={lobbyEula} onChange={setLobbyEula} disabled={busy} />
        </div>
      )}

      {message && <MessageLine kind={message.kind} message={message.text} />}

      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
        <p className="text-xs text-muted-foreground">{t("auth:setup_mode_policy_note")}</p>
        <Button size="sm" disabled={busy || !dirty || eulaBlocked} onClick={() => void save()}>
          {saving ? <Loader2 className="animate-spin" /> : <Save />}
          {t("admin:features_save")}
        </Button>
      </div>
    </div>
  );
}
