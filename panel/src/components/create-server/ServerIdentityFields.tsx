import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { hostFor, type RuntimeConfig } from "@/lib/config";
import { DISPLAY_NAME_MAX } from "@/lib/naming";
import { cn } from "@/lib/utils";
import { identityIssue, type RefusedIdentity } from "./createServer.utils";

interface ServerIdentityFieldsProps {
  cfg: RuntimeConfig;
  displayName: string;
  name: string;
  /** Absent for a program, which has no join address. */
  subdomain?: string;
  refused: RefusedIdentity | null;
  slugEditorOpen: boolean;
  onChangeTitle: (value: string) => void;
  onToggleSlugEditor: () => void;
  onChangeName: (value: string) => void;
  onChangeSubdomain?: (value: string) => void;
}

export function ServerIdentityFields({
  cfg,
  displayName,
  name,
  subdomain,
  refused,
  slugEditorOpen,
  onChangeTitle,
  onToggleSlugEditor,
  onChangeName,
  onChangeSubdomain,
}: ServerIdentityFieldsProps) {
  const { t } = useTranslation("servers");
  const refusedInput = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (refused) refusedInput.current?.focus();
  }, [refused]);

  function errorOf(field: RefusedIdentity["field"], value: string): string | null {
    if (refused?.field === field && refused.value === value) return refused.message;
    const issue = identityIssue(value);
    if (!issue) return null;
    return issue === "reserved" ? t("create_server_name_reserved", { name: value }) : t("create_server_name_invalid");
  }

  const nameError = errorOf("name", name);
  const hasAddress = subdomain !== undefined;
  const subdomainError = hasAddress ? errorOf("subdomain", subdomain) : null;
  const hintClass = (error: string | null) => (error ? "text-xs text-destructive" : "text-xs text-muted-foreground");
  const previewSub = hasAddress && (subdomain || name);
  const previewHost = previewSub && hostFor(previewSub, cfg);

  function subdomainHint(): string {
    if (!previewSub) return t("create_server_subdomain_hint_auto");
    if (!previewHost) return t("create_server_subdomain_hint_no_domain", { sub: previewSub });
    return t("create_server_subdomain_hint", { host: previewHost });
  }

  function preview(): string {
    if (!name) return t(displayName.trim() ? "create_server_id_auto" : "create_server_id_pending");
    if (!previewHost) return t("create_server_id_preview", { name });
    return t("create_server_address_preview", { name, host: previewHost });
  }

  return (
    <>
      <div className="grid gap-2">
        <Label htmlFor="cs-title">{t("create_server_title_name")}</Label>
        <Input
          id="cs-title"
          placeholder={t("create_server_display_name_placeholder")}
          maxLength={DISPLAY_NAME_MAX}
          value={displayName}
          onChange={(e) => onChangeTitle(e.target.value)}
        />
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className={name ? "truncate font-mono" : "truncate"}>{preview()}</span>
          <button
            type="button"
            aria-expanded={slugEditorOpen}
            disabled={slugEditorOpen && !!(nameError || subdomainError)}
            onClick={onToggleSlugEditor}
            className="shrink-0 font-medium text-primary enabled:hover:underline disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t(slugEditorOpen ? "create_server_hide_identity" : "create_server_edit_identity")}
          </button>
        </div>
      </div>

      {slugEditorOpen && (
        <div className={cn("grid gap-4 rounded-lg border border-border bg-muted/20 p-3", hasAddress && "sm:grid-cols-2")}>
          <div className="grid gap-2">
            <Label htmlFor="cs-name">{t("create_server_name")}</Label>
            <Input
              id="cs-name"
              ref={refused?.field === "name" ? refusedInput : undefined}
              placeholder={t("create_server_name_placeholder")}
              value={name}
              onChange={(e) => onChangeName(e.target.value.toLowerCase())}
              aria-invalid={nameError !== null}
              aria-describedby="cs-name-hint"
            />
            <p id="cs-name-hint" className={hintClass(nameError)}>
              {nameError ?? t("create_server_name_hint")}
            </p>
          </div>

          {hasAddress && (
            <div className="grid gap-2">
              <Label htmlFor="cs-sub">{t("create_server_subdomain")}</Label>
              <Input
                id="cs-sub"
                ref={refused?.field === "subdomain" ? refusedInput : undefined}
                placeholder={t("create_server_subdomain_placeholder")}
                value={subdomain}
                onChange={(e) => onChangeSubdomain?.(e.target.value.toLowerCase())}
                aria-invalid={subdomainError !== null}
                aria-describedby="cs-sub-hint"
              />
              <p id="cs-sub-hint" className={hintClass(subdomainError)}>
                {subdomainError ?? subdomainHint()}
              </p>
            </div>
          )}
        </div>
      )}
    </>
  );
}
