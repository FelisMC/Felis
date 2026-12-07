import { useState, type FormEvent } from "react";
import { CheckCircle2, Trash2, ChevronRight, Search, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Loading, ErrorState } from "@/components/States";
import { InlineError } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import type { LinkedAccount, MinecraftProfile } from "@/lib/types";
import { useAsync, useConfig } from "@/lib/hooks";
import { useCapabilities } from "@/lib/features";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { entryAddress } from "@/lib/config";
import { CopyAddress } from "@/components/CopyAddress";

export function LinkedState({
  uuid,
  links,
  staff,
  keepLastLink,
  onRequestUnlink,
}: {
  uuid: string | null;
  links: LinkedAccount[];
  staff: boolean;
  keepLastLink: boolean;
  onRequestUnlink: (mcUUID: string) => void;
}) {
  const { t, i18n } = useTranslation("account");
  return (
    <div className="space-y-3">
      <div className="flex items-center gap-2 font-medium text-foreground">
        <CheckCircle2 className="h-4 w-4 text-emerald-500" />
        {t("linked_title")}
      </div>
      <p className="text-muted-foreground">{t(staff ? "staff_linked_desc" : "linked_desc")}</p>
      {links.length > 0 ? (
        <>
          <ul className="space-y-2">
            {links.map((link) => (
              <li
                key={link.mc_uuid}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border/70 px-3 py-2"
              >
                <div className="min-w-0 space-y-0.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                      {link.mc_uuid}
                    </code>
                    <span className="rounded bg-secondary px-1.5 py-0.5 text-xs text-secondary-foreground">
                      {link.auth_source}
                    </span>
                  </div>
                  <div className="text-xs text-muted-foreground">
                    {formatAbsolute(link.verified_at, i18n.language)}
                  </div>
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={keepLastLink}
                  aria-label={t("unlink_aria", { uuid: link.mc_uuid })}
                  onClick={() => onRequestUnlink(link.mc_uuid)}
                >
                  <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                  {t("unlink_button")}
                </Button>
              </li>
            ))}
          </ul>
          {keepLastLink && (
            <p className="text-xs text-muted-foreground">{t("unlink_last_hint")}</p>
          )}
        </>
      ) : (
        uuid && (
          <div className="flex items-center gap-2 text-muted-foreground">
            <span className="text-xs uppercase tracking-wide">{t("uuid_label")}</span>
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
              {uuid}
            </code>
          </div>
        )
      )}
    </div>
  );
}

export function StaffLinkForm({ onLinked }: { onLinked: (uuid: string) => void }) {
  const { t } = useTranslation("account");
  const sources = useAsync(() => api.linkSources(), []);
  const reauth = useReauth();
  const [selected, setSelected] = useState("");
  const [input, setInput] = useState("");
  const [preview, setPreview] = useState<MinecraftProfile | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const source = selected || sources.data?.sources[0]?.tag || "";
  const available = sources.data?.sources.find((item) => item.tag === source)?.lookup_available;

  async function lookup(e: FormEvent) {
    e.preventDefault();
    if (busy || !input.trim()) return;
    setBusy(true);
    setError(null);
    setPreview(null);
    try {
      setPreview(await api.lookupProfile(source, input.trim()));
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function confirm() {
    if (busy || !preview) return;
    setBusy(true);
    setError(null);
    try {
      const result = await reauth.guard(() => api.linkProfile(preview.source, preview.profile_uuid));
      onLinked(result.mc_uuid);
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  if (sources.loading && !sources.data) return <Loading label={t("staff_sources_loading")} />;
  if (sources.error) return <ErrorState error={sources.error} onRetry={sources.reload} />;

  const list = sources.data?.sources ?? [];
  const empty = list.length === 0;
  const sourceLabel = (tag: string) => tag === "mojang" ? t("staff_source_mojang") : tag;
  return (
    <div className="space-y-4">
      <div className="max-w-3xl space-y-2 text-sm leading-relaxed text-muted-foreground">
        <p>{t("staff_link_desc")}</p>
        <p>{t("staff_source_help")}</p>
      </div>
      {empty && (
        <div
          role="status"
          className="max-w-3xl rounded-md border border-amber-500/35 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-900 dark:text-amber-200"
        >
          {t("staff_sources_empty")}
        </div>
      )}
      <form onSubmit={lookup} className="grid max-w-3xl gap-4 sm:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor="role-source">{t("staff_source")}</Label>
          <Select value={source} disabled={busy || empty} onValueChange={(value) => { setSelected(value); setPreview(null); setError(null); }}>
            <SelectTrigger id="role-source"><SelectValue placeholder={t("staff_source")} /></SelectTrigger>
            <SelectContent>
              {list.map((item) => <SelectItem key={item.tag} value={item.tag}>{sourceLabel(item.tag)}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className="space-y-2">
          <Label htmlFor="role-profile">{t("staff_profile")}</Label>
          <Input id="role-profile" value={input} disabled={busy || empty} maxLength={64} autoComplete="off" spellCheck={false}
            onChange={(e) => { setInput(e.target.value); setPreview(null); setError(null); }} />
        </div>
        {available === false && <p className="text-muted-foreground sm:col-span-2">{t("staff_lookup_unsupported")}</p>}
        <div className="sm:col-span-2">
          <Button type="submit" disabled={busy || empty || !available || !input.trim()}>
            {busy ? <Loader2 className="animate-spin" /> : <Search />}
            {t(busy ? "staff_working" : "staff_lookup")}
          </Button>
        </div>
      </form>
      {preview && (
        <div className="space-y-3 rounded-md border border-border p-4 max-w-3xl">
          <p className="font-medium">{preview.name}</p>
          <p className="text-muted-foreground">{sourceLabel(preview.source)}</p>
          <code className="block break-all font-mono text-xs">{preview.profile_uuid}</code>
          <p className="text-muted-foreground">{t("staff_confirm_desc")}</p>
          <Button disabled={busy} onClick={() => void confirm()}>{t(busy ? "staff_working" : "staff_confirm")}</Button>
        </div>
      )}
      <InlineError message={error} />
      {reauth.dialog}
    </div>
  );
}

export function MinecraftGuide() {
  const { t } = useTranslation("account");
  const cfg = useConfig();
  const { lobbyEnabled } = useCapabilities();
  if (!cfg || cfg.nano) return null;
  const gameVersionKey = !lobbyEnabled ? "game_version_no_lobby" : "game_version";
  const entry = entryAddress(cfg);
  return (
    <details className="group mt-4 border-t border-border pt-4 space-y-3">
      <summary
        className={[
          "flex cursor-pointer list-none items-center gap-2 text-sm font-medium transition-colors",
          "hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden",
        ].join(" ")}
      >
        <ChevronRight className="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" />
        {t("game_guide")}
      </summary>
      <p className="text-muted-foreground">
        {cfg.gameVersion ? t(gameVersionKey, { version: cfg.gameVersion }) : t("game_version_unknown")}
      </p>
      {entry && <CopyAddress address={entry} />}
      <p className="text-muted-foreground">{t(!lobbyEnabled ? "game_lobby_no_lobby" : "game_lobby")}</p>
      <p className="text-muted-foreground">{t("game_thirdparty")}</p>
    </details>
  );
}

// Uppercasing is display feedback; server-side normalization remains authoritative.
export function LinkForm({
  code,
  setCode,
  submitting,
  error,
  onSubmit,
}: {
  code: string;
  setCode: (v: string) => void;
  submitting: boolean;
  error: string | null;
  onSubmit: (e: FormEvent) => void;
}) {
  const { t } = useTranslation("account");
  return (
    <ol className="space-y-4">
      <li className="flex gap-3">
        <StepBadge n={1} />
        <div className="space-y-1">
          <p className="font-medium text-foreground">{t("step1_title")}</p>
          <p className="text-muted-foreground">
            {t("step1_desc_prefix")}
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
              /link
            </code>
            {t("step1_desc_suffix")}
          </p>
        </div>
      </li>
      <li className="flex gap-3">
        <StepBadge n={2} />
        <div className="w-full space-y-2">
          <p className="font-medium text-foreground">{t("step2_title")}</p>
          <form onSubmit={onSubmit} className="space-y-2">
            <Label htmlFor="link-code">{t("link_code")}</Label>
            <div className="flex gap-2">
              <Input
                id="link-code"
                value={code}
                onChange={(e) => setCode(e.target.value.toUpperCase())}
                placeholder={t("link_code_placeholder")}
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                maxLength={8}
                className="max-w-[14rem] font-mono uppercase tracking-[0.3em]"
                aria-invalid={error ? true : undefined}
              />
              <Button
                type="submit"
                disabled={submitting || code.trim().length === 0}
              >
                {submitting ? t("verifying") : t("verify_btn")}
              </Button>
            </div>
            <InlineError message={error} />
          </form>
        </div>
      </li>
    </ol>
  );
}

// Both source and target migration controls remain available; transfer codes still require in-game initiation and step-up proof.

export function StepBadge({ n }: { n: number }) {
  return (
    <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-primary/10 text-xs font-semibold text-primary">
      {n}
    </span>
  );
}
