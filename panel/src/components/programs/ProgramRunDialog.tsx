import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { uploadFile } from "@/components/files/uploadFile";
import { InlineError } from "@/components/MessageLine";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { api, humanizeError } from "@/lib/api";
import { formatBytes, splitImageRef } from "@/lib/format";
import { useUnsavedGuard } from "@/lib/hooks";
import type { ProgramSpec, ServerStatus } from "@/lib/types";
import { runReady, type RunChoice } from "./program.utils";
import { ProgramRunFields } from "./ProgramRunFields";

interface Props {
  name: string;
  status: ServerStatus;
  program: ProgramSpec & { kind: "jar" | "image" };
  onUpdated: () => void;
}

/** ProgramRunDialog changes the jar and its Java version, or the image and its command. */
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
          <DialogDescription>{t(props.program.kind === "jar" ? "run_desc_jar" : "run_desc_image")}</DialogDescription>
        </DialogHeader>
        {open && <RunForm {...props} saving={saving} onSaving={setSaving} onClose={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function RunForm({ name, status, program, onUpdated, saving, onSaving, onClose }: Props & {
  saving: boolean;
  onSaving: (saving: boolean) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation(["programs", "servers", "common"]);
  const toast = useToast();
  const currentImage = splitImageRef(status.image ?? "").tag;
  const [stored] = useState<RunChoice>({
    java: program.java ?? 21,
    jar: program.jar ?? "",
    image: currentImage,
    command: program.command ?? [],
  });
  const [choice, setChoice] = useState(stored);
  const [jarFile, setJarFile] = useState<File | null>(null);
  const [renewImage, setRenewImage] = useState(false);
  const [uploaded, setUploaded] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  useUnsavedGuard(saving, "save");

  const imageChanged = choice.image.trim() !== stored.image;
  const changed = JSON.stringify(choice) !== JSON.stringify(stored) || !!jarFile || renewImage;

  async function save() {
    onSaving(true);
    setError(null);
    try {
      if (program.kind === "image") {
        await api.patchProgram(name, {
          command: choice.command,
          ...((imageChanged || renewImage) && { image: choice.image.trim() }),
        });
      } else {
        const jar = choice.jar.trim();
        if (jarFile) {
          setUploaded(0);
          await uploadFile(name, jar, jarFile, { overwrite: true, onProgress: setUploaded });
        }
        await api.patchProgram(name, { java: choice.java, jar });
      }
      toast.success(t(status.phase === "Stopped" ? "saved" : "saved_restart"));
      onClose();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      onSaving(false);
      setUploaded(null);
      onUpdated();
    }
  }

  return (
    <>
      <div className="grid min-w-0 gap-4">
        <ProgramRunFields
          idPrefix="pr"
          kind={program.kind}
          choice={choice}
          onChange={(change) => setChoice((c) => ({ ...c, ...change }))}
          jarFile={jarFile}
          onJarFile={setJarFile}
          server={name}
          disabled={saving}
        />
        {program.kind === "image" && !imageChanged && (
          <label className="flex cursor-pointer items-start gap-2 text-sm">
            <Checkbox className="mt-0.5" checked={renewImage} disabled={saving} onChange={(e) => setRenewImage(e.target.checked)} />
            <span>
              {t("image_renew")}
              <span className="block text-xs leading-relaxed text-muted-foreground">{t("image_renew_hint")}</span>
            </span>
          </label>
        )}
        {uploaded !== null && jarFile && (
          <p role="status" className="text-xs text-muted-foreground">
            {t("servers:create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarFile.size) })}
          </p>
        )}
        <InlineError message={error} />
      </div>
      <ConfirmFooter
        onCancel={onClose}
        onConfirm={() => void save()}
        disabled={!changed || !runReady(program.kind, choice)}
        loading={saving}
        cancelLabel={t("servers:create_server_cancel")}
        confirmLabel={t("save")}
        confirmVariant="default"
      />
    </>
  );
}
