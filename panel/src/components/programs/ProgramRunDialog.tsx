import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { ErrorState, Loading } from "@/components/States";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import type { ProgramSpec, ServerStatus } from "@/lib/types";
import { runChoiceOf, runIssue, runRequest } from "./program.utils";
import { ProgramRunFields } from "./ProgramRunFields";

interface Props {
  name: string;
  status: ServerStatus;
  program: ProgramSpec;
  onUpdated: () => void;
}

interface RunFormProps extends Props {
  args: string[];
  saving: boolean;
  onSaving: (saving: boolean) => void;
  onClose: () => void;
}

/** ProgramRunDialog changes everything that decides what a program runs. */
export function ProgramRunDialog(props: Props) {
  const { t } = useTranslation("programs");
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!saving) setOpen(next); }}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="shrink-0">{t("change")}</Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("run_title")}</DialogTitle>
          <DialogDescription>{t("run_desc")}</DialogDescription>
        </DialogHeader>
        {open && <StoredRun {...props} saving={saving} onSaving={setSaving} onClose={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}

/** StoredRun reads the stored arguments, which the status leaves out. */
function StoredRun(props: Omit<RunFormProps, "args">) {
  const { name } = props;
  const settings = useAsync(() => api.getStartupSettings(name), [name]);
  if (settings.data) return <RunForm {...props} args={settings.data.args} />;
  return settings.error ? <ErrorState error={settings.error} onRetry={settings.reload} /> : <Loading />;
}

function RunForm({ name, status, program, args, onUpdated, saving, onSaving, onClose }: RunFormProps) {
  const { t } = useTranslation(["programs", "servers"]);
  const toast = useToast();
  const [stored] = useState(() => runChoiceOf(program, status.image ?? "", args));
  const [run, setRun] = useState(stored);
  const [renewImage, setRenewImage] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useUnsavedGuard(saving, "save");

  const { image, ...rest } = runRequest(run);
  const { image: storedImage, ...storedRest } = runRequest(stored);
  const imageChanged = image !== storedImage;
  const restChanged = JSON.stringify(rest) !== JSON.stringify(storedRest);
  const issue = runIssue(run);

  async function save() {
    onSaving(true);
    setError(null);
    try {
      await api.patchProgram(name, { ...(restChanged && rest), ...((imageChanged || renewImage) && { image }) });
      toast.success(t(status.phase === "Stopped" ? "saved" : "saved_restart"));
      onClose();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      onSaving(false);
      onUpdated();
    }
  }

  return (
    <>
      <fieldset disabled={saving} className="grid min-w-0 gap-4">
        <ProgramRunFields
          idPrefix="pr"
          run={run}
          onChange={(change) => setRun((r) => ({ ...r, ...change }))}
          expanded={stored.args.length > 0 || stored.mounts.length > 0 || stored.runAs !== "" || stored.openToServers}
        />
        {!imageChanged && (
          <label className="flex cursor-pointer items-start gap-2 text-sm">
            <Checkbox className="mt-0.5" checked={renewImage} onChange={(e) => setRenewImage(e.target.checked)} />
            <span>
              {t("image_renew")}
              <span className="block text-xs leading-relaxed text-muted-foreground">{t("image_renew_hint")}</span>
            </span>
          </label>
        )}
        <InlineError message={error} />
      </fieldset>
      {issue && <p className="text-right text-xs text-muted-foreground">{t(`issue_${issue}`)}</p>}
      <ConfirmFooter
        onCancel={onClose}
        onConfirm={() => void save()}
        disabled={issue !== null || (!imageChanged && !restChanged && !renewImage)}
        loading={saving}
        cancelLabel={t("servers:create_server_cancel")}
        confirmLabel={t("save")}
        confirmVariant="default"
      />
    </>
  );
}
