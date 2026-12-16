import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { hostFor, type RuntimeConfig } from "@/lib/config";
import { DISPLAY_NAME_MAX, type ServerNameIssue } from "@/lib/naming";

interface ServerIdentityFieldsProps {
  cfg: RuntimeConfig;
  displayName: string;
  name: string;
  subdomain: string;
  nameIssue: ServerNameIssue | null;
  subdomainIssue: ServerNameIssue | null;
  slugEditorOpen: boolean;
  onChangeTitle: (value: string) => void;
  onTitleBlur: () => void;
  onToggleSlugEditor: () => void;
  onChangeName: (value: string) => void;
  onChangeSubdomain: (value: string) => void;
}

export function ServerIdentityFields({
  cfg,
  displayName,
  name,
  subdomain,
  nameIssue,
  subdomainIssue,
  slugEditorOpen,
  onChangeTitle,
  onTitleBlur,
  onToggleSlugEditor,
  onChangeName,
  onChangeSubdomain,
}: ServerIdentityFieldsProps) {
  const { t } = useTranslation("servers");

  const issueText = (issue: ServerNameIssue, value: string) =>
    issue === "reserved" ? t("create_server_name_reserved", { name: value }) : t("create_server_name_invalid");
  const hintClass = (value: string, issue: ServerNameIssue | null) =>
    value && issue ? "text-xs text-destructive" : "text-xs text-muted-foreground";
  const previewSub = subdomain || name || "name";
  const previewHost = hostFor(previewSub, cfg);
  const subdomainHint = previewHost
    ? t("create_server_subdomain_hint", { host: previewHost })
    : t("create_server_subdomain_hint_no_domain", { sub: previewSub });
  let preview = t(displayName.trim() ? "create_server_id_needed" : "create_server_id_pending");
  if (name) {
    preview = previewHost
      ? t("create_server_address_preview", { name, host: previewHost })
      : t("create_server_id_preview", { name });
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
          onBlur={onTitleBlur}
        />
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className={name ? "truncate font-mono" : "truncate"}>{preview}</span>
          <button
            type="button"
            aria-expanded={slugEditorOpen}
            onClick={onToggleSlugEditor}
            className="shrink-0 font-medium text-primary hover:underline"
          >
            {t(slugEditorOpen ? "create_server_hide_identity" : "create_server_edit_identity")}
          </button>
        </div>
      </div>

      {slugEditorOpen && (
        <div className="grid gap-4 rounded-lg border border-border bg-muted/20 p-3 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="cs-name">{t("create_server_name")}</Label>
            <Input
              id="cs-name"
              placeholder={t("create_server_name_placeholder")}
              value={name}
              onChange={(e) => onChangeName(e.target.value.toLowerCase())}
              aria-invalid={!!name && nameIssue !== null}
              aria-describedby="cs-name-hint"
            />
            <p id="cs-name-hint" className={hintClass(name, nameIssue)}>
              {name && nameIssue ? issueText(nameIssue, name) : t("create_server_name_hint")}
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="cs-sub">{t("create_server_subdomain")}</Label>
            <Input
              id="cs-sub"
              placeholder={t("create_server_subdomain_placeholder")}
              value={subdomain}
              onChange={(e) => onChangeSubdomain(e.target.value.toLowerCase())}
              aria-invalid={!!subdomain && subdomainIssue !== null}
              aria-describedby="cs-sub-hint"
            />
            <p id="cs-sub-hint" className={hintClass(subdomain, subdomainIssue)}>
              {subdomain && subdomainIssue ? issueText(subdomainIssue, subdomain) : subdomainHint}
            </p>
          </div>
        </div>
      )}
    </>
  );
}
