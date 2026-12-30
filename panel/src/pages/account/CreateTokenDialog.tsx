import { useState, type SubmitEvent } from "react";
import { AlertTriangle, Check, Copy } from "lucide-react";
import { useTranslation } from "react-i18next";
import { KeyAccessFields } from "@/components/KeyAccessFields";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, humanizeError } from "@/lib/api";
import { useClipboard } from "@/lib/hooks";
import { keyGrant, NEW_KEY_ACCESS } from "@/lib/keyAccess";
import type { CreatedAPIToken } from "@/lib/types";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

const NAME_MAX = 64;

export function CreateTokenDialog({ canCreateAdmin, onClose }: { canCreateAdmin: boolean; onClose: () => void }) {
  const { t } = useTranslation("account");
  const [name, setName] = useState("");
  const [access, setAccess] = useState(NEW_KEY_ACCESS);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<CreatedAPIToken | null>(null);

  const length = [...name.trim()].length;
  const tooLong = length > NAME_MAX;
  const ready = length > 0 && !tooLong && access.scope !== null;

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    const grant = keyGrant(access);
    if (!ready || !grant || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      setCreated(await api.createAPIToken({ name: name.trim(), ...grant }));
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !created && !submitting) onClose();
      }}
    >
      <DialogContent hideClose={created !== null || submitting}>
        {created ? (
          <CreatedKey created={created} onDone={onClose} />
        ) : (
          <form onSubmit={(e) => void submit(e)} className="grid gap-4">
            <DialogHeader>
              <DialogTitle>{t("api_token_create_title")}</DialogTitle>
              <DialogDescription>{t("api_token_create_desc")}</DialogDescription>
            </DialogHeader>
            <div className="grid gap-2">
              <Label htmlFor="api-token-name">{t("api_token_name")}</Label>
              <Input
                id="api-token-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t("api_token_name_placeholder")}
                autoComplete="off"
                spellCheck={false}
                disabled={submitting}
                aria-invalid={tooLong}
              />
              <p className={tooLong ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
                {t("api_token_name_hint")}
              </p>
            </div>
            <KeyAccessFields access={access} onChange={setAccess} canCreateAdmin={canCreateAdmin} disabled={submitting} />
            <InlineError message={error} />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose} disabled={submitting}>
                {t("common:cancel")}
              </Button>
              <Button type="submit" disabled={!ready} loading={submitting}>
                {t("api_token_create_submit")}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

function CreatedKey({ created, onDone }: { created: CreatedAPIToken; onDone: () => void }) {
  const { t } = useTranslation("account");
  const clipboard = useClipboard();
  const copied = clipboard.state === "copied";
  const [copyFailed, setCopyFailed] = useState(false);

  async function copy() {
    setCopyFailed(!(await clipboard.copy(created.token)));
  }

  return (
    <div className="grid gap-4">
      <DialogHeader>
        <DialogTitle>{t("api_token_created_title")}</DialogTitle>
        <DialogDescription>{t("api_token_created_desc", { name: created.name })}</DialogDescription>
      </DialogHeader>
      <div className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-sm">
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-300" />
        <p>{t("api_token_created_warning")}</p>
      </div>
      <code className="block select-all break-all rounded-md bg-muted px-3 py-2 font-mono text-xs text-foreground">
        {created.token}
      </code>
      <InlineError message={copyFailed ? t("api_token_copy_failed") : null} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={() => void copy()} aria-live="polite">
          {copied ? <Check className="text-emerald-500" /> : <Copy />}
          {t(copied ? "api_token_copied" : "api_token_copy")}
        </Button>
        <Button type="button" onClick={onDone}>
          {t("api_token_saved")}
        </Button>
      </DialogFooter>
    </div>
  );
}
