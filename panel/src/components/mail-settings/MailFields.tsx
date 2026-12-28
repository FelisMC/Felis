import { useTranslation } from "react-i18next";
import { FormField, SettingToggleRow } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { MAIL_PORTS, mailCapValid, mailFromValid, mailPasswordDue, mailPortValid } from "./mail.utils";
import type { MailSettingsForm } from "./useMailSettings";

export function MailFields({ idPrefix, form }: { idPrefix: string; form: MailSettingsForm }) {
  const { t } = useTranslation("admin");
  const { saved, draft, set, disabled } = form;
  const portValid = mailPortValid(draft);
  const fromInvalid = draft.from.trim() !== "" && !mailFromValid(draft);
  const capInvalid = !mailCapValid(draft);
  const passwordDue = mailPasswordDue(draft, saved);
  return (
    <>
      <div className="grid gap-5 md:grid-cols-2">
        <FormField id={`${idPrefix}-host`} label={t("mail_host")}>
          <Input
            id={`${idPrefix}-host`}
            value={draft.host}
            disabled={disabled}
            onChange={(e) => set({ host: e.target.value })}
            placeholder="smtp.example.com"
            autoComplete="off"
            spellCheck={false}
          />
        </FormField>
        <FormField
          id={`${idPrefix}-port`}
          label={t("mail_port")}
          hint={portValid ? null : t("mail_port_unsupported", { port: draft.port })}
        >
          <Select
            value={portValid ? String(draft.port) : ""}
            disabled={disabled}
            onValueChange={(value) => set({ port: Number(value) })}
          >
            <SelectTrigger id={`${idPrefix}-port`}>
              <SelectValue placeholder={String(draft.port)} />
            </SelectTrigger>
            <SelectContent>
              {MAIL_PORTS.map((port) => (
                <SelectItem key={port} value={String(port)}>{t(`mail_port_${port}`)}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </FormField>
        <FormField
          id={`${idPrefix}-from`}
          label={t("mail_from")}
          hint={t("mail_from_hint")}
          error={fromInvalid ? t("mail_from_invalid") : null}
        >
          <Input
            id={`${idPrefix}-from`}
            type="email"
            value={draft.from}
            disabled={disabled}
            onChange={(e) => set({ from: e.target.value })}
            placeholder="noreply@example.com"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={fromInvalid || undefined}
          />
        </FormField>
        <FormField id={`${idPrefix}-user`} label={t("mail_username")}>
          <Input
            id={`${idPrefix}-user`}
            value={draft.username}
            disabled={disabled}
            onChange={(e) => set({ username: e.target.value })}
            autoComplete="off"
            spellCheck={false}
          />
        </FormField>
        <FormField
          id={`${idPrefix}-password`}
          label={t("mail_password")}
          hint={t("mail_password_hint")}
          error={passwordDue ? t("mail_password_due") : null}
        >
          <Input
            id={`${idPrefix}-password`}
            type="password"
            value={draft.password}
            disabled={disabled}
            onChange={(e) => set({ password: e.target.value })}
            placeholder={saved?.password_set && !passwordDue ? t("mail_password_kept") : ""}
            autoComplete="new-password"
            aria-invalid={passwordDue || undefined}
          />
        </FormField>
        <FormField
          id={`${idPrefix}-cap`}
          label={t("mail_cap")}
          hint={capInvalid ? null : t("mail_cap_hint")}
          error={capInvalid ? t("mail_cap_hint") : null}
        >
          <Input
            id={`${idPrefix}-cap`}
            inputMode="numeric"
            value={draft.maxPerHour}
            placeholder="120"
            disabled={disabled}
            onChange={(e) => set({ maxPerHour: e.target.value })}
            aria-invalid={capInvalid || undefined}
          />
        </FormField>
      </div>
      <SettingToggleRow
        id={`${idPrefix}-tls`}
        label={t("mail_tls")}
        hint={t("mail_tls_hint")}
        className="border-t border-border/60 pt-4"
        control={
          <Switch
            id={`${idPrefix}-tls`}
            checked={draft.requireTLS}
            disabled={disabled}
            onCheckedChange={(requireTLS) => set({ requireTLS })}
          />
        }
      />
    </>
  );
}
