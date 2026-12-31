import { useEffect, useRef, useState } from "react";
import { FileArchive, Plus, Waypoints, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { computeResourceState, refusedField, type RefusedIdentity } from "@/components/create-server/createServer.utils";
import { ServerIdentityFields } from "@/components/create-server/ServerIdentityFields";
import { ServerNodeField } from "@/components/create-server/ServerNodeField";
import { ServerResourcesFields } from "@/components/create-server/ServerResourcesFields";
import { StartCheckbox } from "@/components/create-server/StartCheckbox";
import { uploadFile } from "@/components/files/uploadFile";
import { InlineError } from "@/components/MessageLine";
import { extraPortsValid } from "@/components/server-config/config.utils";
import { EnvList } from "@/components/server-config/EnvList";
import { ExtraPortList } from "@/components/server-config/ExtraPortList";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { api, errorCode, humanizeError } from "@/lib/api";
import { isDistributedConfig } from "@/lib/capabilities";
import type { RuntimeConfig } from "@/lib/config";
import { formatBytes } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { deriveServerSlug } from "@/lib/naming";
import {
  createProgramBlocker,
  createProgramRequest,
  NEW_PROGRAM,
  PRESETS,
  startNeeds,
  withChosenJar,
  type CreateProgramForm,
  type Preset,
} from "./createProgram.utils";
import { MIN_PROGRAM_MEMORY_GIB, type RunChoice } from "./program.utils";
import { ProgramFilesField } from "./ProgramFilesField";
import { ProgramRunFields } from "./ProgramRunFields";

const PRESET_BUTTONS: { preset: Preset; icon: LucideIcon }[] = [
  { preset: "frp", icon: Waypoints },
  { preset: "java", icon: FileArchive },
];

interface Props {
  cfg: RuntimeConfig;
  /** Called when no answer to a create arrived, so the page rereads its programs. */
  onOutcomeUnknown: () => void;
}

/** CreateProgramDialog creates a program, uploads its first files, then opens its page. */
export function CreateProgramDialog({ cfg, onOutcomeUnknown }: Props) {
  const { t } = useTranslation(["programs", "servers"]);
  const navigate = useNavigate();
  const toast = useToast();
  const distributed = isDistributedConfig(cfg);

  const [open, setOpen] = useState(false);
  const nodes = useAsync(() => (open && distributed ? api.nodes() : Promise.resolve(null)), [open, distributed]);
  const workers = (nodes.data ?? []).filter((n) => n.role === "worker" && n.ready && n.approved);
  const usage = useAsync(() => (open ? api.fleetUsage({ freeMemory: true }) : Promise.resolve(null)), [open]);

  const [draft, setDraft] = useState(NEW_PROGRAM);
  const [files, setFiles] = useState<File[]>([]);
  const [slugTouched, setSlugTouched] = useState(false);
  const [showSlugField, setShowSlugField] = useState(false);
  const [start, setStart] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [refused, setRefused] = useState<RefusedIdentity | null>(null);
  // Another attempt could create a second program until the person has checked the list.
  const [outcomeUnknown, setOutcomeUnknown] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [created, setCreated] = useState<string | null>(null);
  const [uploaded, setUploaded] = useState<number | null>(null);
  const [destination, setDestination] = useState<string | null>(null);
  const work = useRef<AbortController | null>(null);

  // Leaving the page stops the upload.
  useEffect(() => () => work.current?.abort(), []);

  // An effect, so that the upload guard is released before the page changes.
  useEffect(() => {
    if (destination) navigate(destination);
  }, [destination, navigate]);

  // The only worker needs no choice.
  const form: CreateProgramForm = { ...draft, nodeName: draft.nodeName || (workers.length === 1 ? workers[0].name : "") };
  const resources = computeResourceState({
    cpuInput: form.cpu,
    memoryInput: form.memory,
    storageInput: form.storage,
    memoryTouched: true,
    freeMemory: usage.data?.freeMemory,
    distributed,
    nodeName: form.nodeName,
    workers,
    minMemoryGiB: MIN_PROGRAM_MEMORY_GIB,
  });
  const totalBytes = files.reduce((sum, file) => sum + file.size, 0);
  const missing = startNeeds(form, files);
  useUnsavedGuard(submitting && files.length > 0, "upload");
  const blocker = createProgramBlocker(form, resources, distributed ? workers : null);
  const canSubmit = !submitting && !outcomeUnknown && (!!created || blocker === null);
  const ports = form.ports.map(({ protocol, port }) => ({ protocol, port: Number(port) }));

  function edit(change: Partial<CreateProgramForm>) {
    setDraft((f) => ({ ...f, ...change }));
    setError(null);
  }

  function editRun(change: Partial<RunChoice>) {
    edit({ run: { ...form.run, ...change } });
  }

  function chooseFiles(next: File[]) {
    setFiles(next);
    edit({ run: withChosenJar(form.run, next) });
  }

  function applyPreset(preset: Preset) {
    const { run, ...size } = PRESETS[preset];
    edit({ run: withChosenJar(run, files), ...size });
  }

  /** Leaves the parent's list alone, since the new program's page opens next. */
  function openProgram(name: string) {
    setOpen(false);
    setDraft(NEW_PROGRAM);
    setFiles([]);
    setSlugTouched(false);
    setShowSlugField(false);
    setStart(true);
    setCreated(null);
    setDestination(`/servers/${name}${missing === "tunnels" ? "/tunnels" : ""}`);
  }

  function openChange(next: boolean) {
    if (!next && submitting && !created) return;
    if (!next && created) {
      work.current?.abort();
      openProgram(created);
      return;
    }
    setOpen(next);
    if (!next) return;
    setError(null);
    setRefused(null);
    setOutcomeUnknown(false);
  }

  async function submit() {
    const controller = new AbortController();
    work.current = controller;
    const retried = created !== null;
    setSubmitting(true);
    setError(null);
    setRefused(null);
    let name = created;
    try {
      name ??= (await api.createProgram(createProgramRequest(form, resources, distributed))).name;
      setCreated(name);
      if (!controller.signal.aborted) await uploadFiles(name, retried, controller.signal);
      if (controller.signal.aborted) return;
      if (start && !missing) await startProgram(name);
      if (controller.signal.aborted) return;
      openProgram(name);
    } catch (e) {
      if (controller.signal.aborted) return;
      if (name) setError(t("servers:create_server_upload_failed", { error: humanizeError(e) }));
      else showCreateError(e);
    } finally {
      setSubmitting(false);
      setUploaded(null);
    }
  }

  async function uploadFiles(name: string, overwrite: boolean, signal: AbortSignal) {
    let sent = 0;
    for (const file of files) {
      const before = sent;
      setUploaded(before);
      await uploadFile(name, file.name, file, { overwrite, signal, onProgress: (bytes) => setUploaded(before + bytes) });
      sent += file.size;
    }
  }

  /** A refused start leaves a created program, so its reason is shown over the program's page. */
  async function startProgram(name: string) {
    try {
      await api.wake(name);
    } catch (e) {
      toast.error(t("servers:create_server_start_failed", { error: humanizeError(e) }));
    }
  }

  function showCreateError(e: unknown) {
    const code = errorCode(e);
    // A gateway's error page hides whether the platform finished the creation.
    if (code === "request_outcome_unknown" || code === "upstream_unavailable") {
      setOutcomeUnknown(true);
      onOutcomeUnknown();
      return;
    }
    if (!refusedField(code)) {
      setError(humanizeError(e));
      return;
    }
    setRefused({ field: "name", value: form.name, message: humanizeError(e) });
    setShowSlugField(true);
  }

  return (
    <Dialog open={open} onOpenChange={openChange}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5">
          <Plus className="h-4 w-4" />
          {t("create_btn")}
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-2xl" onEscapeKeyDown={(e) => { if (submitting) e.preventDefault(); }}>
        <DialogHeader>
          <DialogTitle>{t("create_title")}</DialogTitle>
          <DialogDescription>{t("create_desc")}</DialogDescription>
        </DialogHeader>

        <fieldset disabled={submitting || !!created} className="grid min-w-0 gap-4">
          <div className="space-y-2 rounded-lg border border-border bg-muted/40 p-3">
            <div className="flex flex-wrap items-center gap-2">
              <span className="mr-1 text-sm font-medium">{t("presets")}</span>
              {PRESET_BUTTONS.map(({ preset, icon: Icon }) => (
                <Button key={preset} type="button" size="sm" variant="outline" onClick={() => applyPreset(preset)}>
                  <Icon className="h-4 w-4" />
                  {t(`preset_${preset}`)}
                </Button>
              ))}
            </div>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("presets_hint")}</p>
          </div>

          <ServerIdentityFields
            cfg={cfg}
            displayName={form.displayName}
            name={form.name}
            refused={refused}
            slugEditorOpen={showSlugField}
            onChangeTitle={(displayName) => edit({ displayName, ...(!slugTouched && { name: deriveServerSlug(displayName) }) })}
            onToggleSlugEditor={() => setShowSlugField((v) => !v)}
            onChangeName={(name) => { setSlugTouched(name !== ""); edit({ name }); }}
          />

          <ProgramRunFields
            idPrefix="cp"
            run={form.run}
            onChange={editRun}
            more={
              <>
                <fieldset className="min-w-0 space-y-3 rounded-md border border-border p-3">
                  <legend className="px-1 text-sm font-medium">{t("servers:extra_ports_title")}</legend>
                  <p id="cp-ports-hint" className="text-xs leading-relaxed text-muted-foreground">{t("ports_hint")}</p>
                  <ExtraPortList
                    id="cp-ports"
                    ports={form.ports}
                    invalid={!extraPortsValid(ports, true)}
                    disabled={submitting || !!created}
                    onChange={(next) => edit({ ports: next })}
                  />
                </fieldset>
                <EnvList id="cp" env={form.env} onChange={(env) => edit({ env })} />
              </>
            }
          >
            <ProgramFilesField id="cp-files" files={files} onChange={chooseFiles} />
          </ProgramRunFields>

          {distributed && (
            <ServerNodeField
              nodeName={form.nodeName}
              workers={workers}
              loading={nodes.loading}
              error={nodes.error}
              onChange={(nodeName) => edit({ nodeName })}
            />
          )}

          <ServerResourcesFields
            cpu={resources.cpu}
            memory={resources.memory}
            storage={form.storage}
            memoryLeft={resources.memoryLeft}
            storageLeft={resources.storageLeft}
            freeBytes={null}
            freeMB={resources.freeMB}
            memoryIssue={resources.memoryIssue}
            storageIssue={resources.storageIssue}
            overFree={resources.overFree}
            onCpuChange={(cpu) => edit({ cpu })}
            onMemoryChange={(memory) => edit({ memory })}
            onStorageChange={(storage) => edit({ storage })}
          />

          <StartCheckbox checked={start} missing={missing && t(`start_needs_${missing}`)} onChange={setStart} />

          {uploaded !== null && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("servers:create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(totalBytes) })}
            </p>
          )}
          <InlineError message={outcomeUnknown ? t("servers:create_server_outcome_unknown") : error} />
        </fieldset>

        {!created && blocker && <p className="text-right text-xs text-muted-foreground">{t(blocker)}</p>}
        <ConfirmFooter
          onCancel={() => openChange(false)}
          onConfirm={submit}
          disabled={!canSubmit}
          loading={submitting && !(created && files.length > 0)}
          cancelLabel={t(created ? "servers:create_server_close" : "servers:create_server_cancel")}
          confirmLabel={t(created && !submitting ? "create_retry" : "servers:create_server_submit")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}
