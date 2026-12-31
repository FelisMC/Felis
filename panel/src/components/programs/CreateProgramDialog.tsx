import { useEffect, useRef, useState } from "react";
import { Container, FileArchive, Plus, Waypoints, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { computeResourceState, formatSelfQuotaSummary, refusedField, type RefusedIdentity } from "@/components/create-server/createServer.utils";
import { ServerIdentityFields } from "@/components/create-server/ServerIdentityFields";
import { ServerNodeField } from "@/components/create-server/ServerNodeField";
import { ServerResourcesFields } from "@/components/create-server/ServerResourcesFields";
import { StartCheckbox } from "@/components/create-server/StartCheckbox";
import { uploadFile } from "@/components/files/uploadFile";
import { InlineError } from "@/components/MessageLine";
import { OptionCard } from "@/components/OptionCard";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { api, errorCode, humanizeError } from "@/lib/api";
import { isDistributedConfig } from "@/lib/capabilities";
import type { RuntimeConfig } from "@/lib/config";
import { formatBytes } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { deriveServerSlug } from "@/lib/naming";
import type { ProgramKind, ServerQuota } from "@/lib/types";
import { cn } from "@/lib/utils";
import { CreateFrpFields } from "./CreateFrpFields";
import {
  createProgramBlocker,
  createProgramRequest,
  firstFrpSettings,
  missingForStart,
  newProgramForm,
  SUGGESTED_SIZE,
  type CreateProgramForm,
} from "./createProgram.utils";
import { MIN_PROGRAM_MEMORY_GIB, programKinds } from "./program.utils";
import { ProgramRunFields } from "./ProgramRunFields";

const KIND_ICON: Record<ProgramKind, LucideIcon> = { frpc: Waypoints, jar: FileArchive, image: Container };

interface Props {
  cfg: RuntimeConfig;
  /** The caller's own quota; absent for the staff, whose programs have no owner. */
  quota?: ServerQuota;
  /** Called when no answer to a create arrived, so the page rereads its programs. */
  onOutcomeUnknown: () => void;
}

/** CreateProgramDialog creates a program, then opens its page. */
export function CreateProgramDialog({ cfg, quota, onOutcomeUnknown }: Props) {
  const { t } = useTranslation(["programs", "servers"]);
  const navigate = useNavigate();
  const toast = useToast();
  const staff = !quota;
  const distributed = staff && isDistributedConfig(cfg);

  const [open, setOpen] = useState(false);
  const nodes = useAsync(() => (open && distributed ? api.nodes() : Promise.resolve(null)), [open, distributed]);
  const workers = (nodes.data ?? []).filter((n) => n.role === "worker" && n.ready && n.approved);
  const usage = useAsync(() => (open && staff ? api.fleetUsage({ freeMemory: true }) : Promise.resolve(null)), [open, staff]);

  const [draft, setDraft] = useState(newProgramForm);
  const [slugTouched, setSlugTouched] = useState(false);
  const [showSlugField, setShowSlugField] = useState(false);
  const [start, setStart] = useState(true);
  const [jarFile, setJarFile] = useState<File | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [refused, setRefused] = useState<RefusedIdentity | null>(null);
  // Another attempt could create a second program until the person has checked the list.
  const [outcomeUnknown, setOutcomeUnknown] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [created, setCreated] = useState<string | null>(null);
  const [uploaded, setUploaded] = useState<number | null>(null);
  const [destination, setDestination] = useState<string | null>(null);
  const work = useRef<AbortController | null>(null);

  // Leaving the page stops the jar upload.
  useEffect(() => () => work.current?.abort(), []);

  // An effect, so that the upload guard is released before the page changes.
  useEffect(() => {
    if (destination) navigate(destination);
  }, [destination, navigate]);

  // The only worker needs no choice.
  const form: CreateProgramForm = { ...draft, nodeName: draft.nodeName || (workers.length === 1 ? workers[0].name : "") };
  const suggested = SUGGESTED_SIZE[form.kind];
  const storage = form.storage ?? suggested.storage;
  const resources = computeResourceState({
    cpuInput: form.cpu,
    memoryInput: form.memory ?? suggested.memory,
    storageInput: storage,
    memoryTouched: true,
    selfQuota: quota,
    freeMemory: usage.data?.freeMemory,
    distributed,
    nodeName: form.nodeName,
    workers,
    minMemoryGiB: MIN_PROGRAM_MEMORY_GIB,
  });
  const quotaSummary = resources.limits && resources.quotaUsage ? formatSelfQuotaSummary(resources.limits, resources.quotaUsage) : null;

  const uploadJar = form.kind === "jar" && !!jarFile;
  const missing = missingForStart(form, jarFile);
  useUnsavedGuard(submitting && uploadJar, "upload");
  const blocker = createProgramBlocker(form, resources, distributed ? workers : null);
  const canSubmit = !submitting && !outcomeUnknown && (!!created || blocker === null);

  function edit(change: Partial<CreateProgramForm>) {
    setDraft((f) => ({ ...f, ...change }));
    setError(null);
  }

  /** Leaves the parent's list alone, since the new program's page opens next. */
  function openProgram(name: string, needsTunnels: boolean) {
    setOpen(false);
    setDraft(newProgramForm());
    setSlugTouched(false);
    setShowSlugField(false);
    setStart(true);
    setJarFile(null);
    setCreated(null);
    setDestination(`/servers/${name}${needsTunnels ? "/tunnels" : ""}`);
  }

  function openChange(next: boolean) {
    if (!next && submitting && !created) return;
    if (!next && created) {
      work.current?.abort();
      openProgram(created, form.kind === "frpc");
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
      if (!controller.signal.aborted) await writeContent(name, retried, controller.signal);
      if (controller.signal.aborted) return;
      if (start && !missing) await startProgram(name);
      if (controller.signal.aborted) return;
      openProgram(name, form.kind === "frpc" && !form.frp.publishGame);
    } catch (e) {
      if (controller.signal.aborted) return;
      if (name) setError(t(uploadJar ? "servers:create_server_upload_failed" : "create_frp_failed", { error: humanizeError(e) }));
      else showCreateError(e);
    } finally {
      setSubmitting(false);
      setUploaded(null);
    }
  }

  async function writeContent(name: string, retried: boolean, signal: AbortSignal) {
    if (uploadJar && jarFile) {
      setUploaded(0);
      await uploadFile(name, form.run.jar.trim(), jarFile, { overwrite: retried, onProgress: setUploaded, signal });
    }
    if (form.kind === "frpc") {
      const revision = retried ? (await api.readFrp(name)).revision : "";
      await api.writeFrp(name, firstFrpSettings(name, form.frp, revision));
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
          <DialogDescription>{t(staff ? "create_desc" : "create_desc_self")}</DialogDescription>
        </DialogHeader>

        <fieldset disabled={submitting || !!created} className="grid min-w-0 gap-4">
          {quotaSummary && (
            <p className="rounded-md border border-border bg-muted/40 p-2.5 text-xs text-muted-foreground">
              {t(quotaSummary.cpu ? "servers:self_create_quota_cpu" : "servers:self_create_quota", quotaSummary)}
            </p>
          )}

          <div role="radiogroup" aria-label={t("create_kind")} className={cn("grid gap-3", staff ? "sm:grid-cols-3" : "sm:grid-cols-2")}>
            {programKinds(staff).map((kind) => (
              <OptionCard
                key={kind}
                active={form.kind === kind}
                icon={KIND_ICON[kind]}
                title={t(`kind_${kind}`)}
                description={t(kind === "frpc" && !staff ? "kind_frpc_desc_self" : `kind_${kind}_desc`)}
                onSelect={() => edit({ kind })}
              />
            ))}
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

          {form.kind === "frpc" ? (
            <CreateFrpFields
              frp={form.frp}
              canPublishGame={staff}
              onChange={(change) => edit({ frp: { ...form.frp, ...change } })}
            />
          ) : (
            <ProgramRunFields
              idPrefix="cp-run"
              kind={form.kind}
              choice={form.run}
              onChange={(change) => {
                setDraft((f) => ({ ...f, run: { ...f.run, ...change } }));
                setError(null);
              }}
              jarFile={jarFile}
              onJarFile={setJarFile}
            />
          )}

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
            storage={storage}
            memoryLeft={resources.memoryLeft}
            storageLeft={resources.storageLeft}
            freeBytes={null}
            freeMB={resources.freeMB}
            memoryIssue={resources.memoryIssue}
            storageIssue={resources.storageIssue}
            overFree={resources.overFree}
            onCpuChange={(cpu) => edit({ cpu })}
            onMemoryChange={(memory) => edit({ memory })}
            onStorageChange={(next) => edit({ storage: next })}
          />

          <StartCheckbox checked={start} missing={missing && t(missing)} onChange={setStart} />

          {uploaded !== null && jarFile && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("servers:create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarFile.size) })}
            </p>
          )}
          <InlineError message={outcomeUnknown ? t("servers:create_server_outcome_unknown") : error} />
        </fieldset>

        {!created && blocker && <p className="text-right text-xs text-muted-foreground">{t(blocker)}</p>}
        <ConfirmFooter
          onCancel={() => openChange(false)}
          onConfirm={submit}
          disabled={!canSubmit}
          loading={submitting && !(created && uploadJar)}
          cancelLabel={t(created ? "servers:create_server_close" : "servers:create_server_cancel")}
          confirmLabel={t(created && !submitting ? "create_retry" : "servers:create_server_submit")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}
