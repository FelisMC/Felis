import { useEffect, useRef, useState } from "react";
import { Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { RetryNote } from "@/components/RetryNote";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { EulaCheckbox } from "@/components/SoftwarePicker";
import { useToast } from "@/components/Toaster";
import { entryOf } from "@/components/image.utils";
import type { SoftwareChoice } from "@/components/software.utils";
import { uploadFile } from "@/components/files/uploadFile";
import { api, errorCode, humanizeError } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { formatBytes } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { isDistributedConfig } from "@/lib/capabilities";
import type { RuntimeConfig } from "@/lib/config";
import { deriveServerSlug } from "@/lib/naming";
import { useTier } from "@/lib/tier";
import type { ServerQuota } from "@/lib/types";
import { InlineError } from "@/components/MessageLine";
import type { AssignUser } from "@/components/AssignServerDialog";
import { ServerIdentityFields } from "./create-server/ServerIdentityFields";
import { ServerNodeField } from "./create-server/ServerNodeField";
import { ServerOwnerField } from "./create-server/ServerOwnerField";
import { ServerPolicyField } from "./create-server/ServerPolicyField";
import { ServerResourcesFields } from "./create-server/ServerResourcesFields";
import { ServerSourceField } from "./create-server/ServerSourceField";
import { StartCheckbox } from "./create-server/StartCheckbox";
import { WorldSeedField } from "./create-server/WorldSeedField";
import {
  buildAdminServerPayload,
  buildMyServerPayload,
  computeResourceState,
  createInitialForm,
  DEFAULT_SOFTWARE,
  defaultPolicy,
  formatSelfQuotaSummary,
  createFormBlocker,
  refusedField,
  resolveDialogDescKey,
  resolveOwnerId,
  type CreateServerForm,
  type OwnerChoice,
  type RefusedIdentity,
} from "./create-server/createServer.utils";

interface Props {
  cfg: RuntimeConfig;
  /** Called when no answer to a create arrived, so the page rereads its servers. */
  onOutcomeUnknown: () => void;
  onOpenChange?: (open: boolean) => void;
  self?: { quota: ServerQuota };
  triggerLabel?: string;
}

/** CreateServerDialog creates a server, then opens its page. */
export function CreateServerDialog({ cfg, onOutcomeUnknown, onOpenChange, self, triggerLabel }: Props) {
  const { t } = useTranslation("servers");
  const navigate = useNavigate();
  const toast = useToast();
  const { features, loaded, reload: reloadFeatures } = useFeatures();
  const teamMode = features.mode === "team";
  const staff = !self;
  const modeKnown = !staff || loaded;
  const canUseImages = staff && features.customImages;
  const showOwner = staff && !teamMode;

  const [open, setOpen] = useState(false);
  const [source, setSource] = useState<"software" | "image">("software");
  const modeRead = useAsync(() => (open && !modeKnown ? reloadFeatures() : Promise.resolve()), [open, modeKnown]);
  const images = useAsync(() => (open && canUseImages ? api.listImages() : Promise.resolve(null)), [open, canUseImages]);
  const distributed = isDistributedConfig(cfg);
  const nodes = useAsync(() => (open && staff && distributed ? api.nodes() : Promise.resolve(null)), [open, staff, distributed]);
  const workers = (nodes.data ?? []).filter((n) => n.role === "worker" && n.ready && n.approved);
  const fleetUsage = useAsync(() => (open && staff ? api.fleetUsage({ freeMemory: true }) : Promise.resolve(null)), [open, staff]);
  const { identity, isOwner } = useTier();

  const [draft, setForm] = useState<CreateServerForm>(() => createInitialForm(staff, teamMode));
  const [slugTouched, setSlugTouched] = useState(false);
  const [subTouched, setSubTouched] = useState(false);
  const [showSlugFields, setShowSlugFields] = useState(false);
  const [policyTouched, setPolicyTouched] = useState(false);
  const [memoryTouched, setMemoryTouched] = useState(false);
  const [owner, setOwner] = useState<OwnerChoice>("me");
  const [ownerUser, setOwnerUser] = useState<AssignUser | null>(null);
  const [software, setSoftware] = useState<SoftwareChoice>(DEFAULT_SOFTWARE);
  const [eula, setEula] = useState(false);
  const [start, setStart] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [refused, setRefused] = useState<RefusedIdentity | null>(null);
  // Another attempt could create a second server until the person has checked the list.
  const [outcomeUnknown, setOutcomeUnknown] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [jarFile, setJarFile] = useState<File | null>(null);
  const [created, setCreated] = useState<string | null>(null);
  const [uploaded, setUploaded] = useState<number | null>(null);
  const [destination, setDestination] = useState<string | null>(null);
  const upload = useRef<AbortController | null>(null);

  // Leaving the page stops the jar upload.
  useEffect(() => () => upload.current?.abort(), []);

  // An effect, so that the upload guard is released before the page changes.
  useEffect(() => {
    if (destination) navigate(`/servers/${destination}`);
  }, [destination, navigate]);

  // The proposed policy follows the runtime mode until one is chosen, and the only worker needs no choice.
  const form: CreateServerForm = {
    ...draft,
    nodeName: draft.nodeName || (workers.length === 1 ? workers[0].name : ""),
    autostartPolicy: policyTouched ? draft.autostartPolicy : defaultPolicy(!staff, teamMode),
  };

  function set<K extends keyof CreateServerForm>(k: K, v: CreateServerForm[K]) {
    setForm((f) => ({ ...f, [k]: v }));
    setError(null);
  }

  function changeTitle(value: string) {
    setForm((f) => {
      const name = slugTouched ? f.name : deriveServerSlug(value);
      return { ...f, displayName: value, name, subdomain: subTouched ? f.subdomain : name };
    });
    setError(null);
  }

  function changeName(value: string) {
    setSlugTouched(value !== "");
    setForm((f) => ({ ...f, name: value, subdomain: subTouched ? f.subdomain : value }));
    setError(null);
  }

  function changeSubdomain(value: string) {
    setSubTouched(value !== "");
    set("subdomain", value);
  }

  function reset() {
    setForm((f) => ({
      ...f,
      name: "",
      subdomain: "",
      displayName: "",
      cpu: null,
      seed: "",
    }));
    setSlugTouched(false);
    setSubTouched(false);
    setShowSlugFields(false);
    setPolicyTouched(false);
    setOwner("me");
    setOwnerUser(null);
    setSoftware(DEFAULT_SOFTWARE);
    setEula(false);
    setStart(true);
    setJarFile(null);
    setCreated(null);
  }

  /** Leaves onOpenChange out: a page that unmounts the dialog on it would cancel the navigation. */
  function openServer(name: string) {
    setOpen(false);
    setSubmitting(false);
    setUploaded(null);
    reset();
    setDestination(name);
  }

  function openChange(next: boolean) {
    if (!next && submitting && !created) return;
    if (!next && created) {
      upload.current?.abort();
      openServer(created);
      return;
    }
    setOpen(next);
    onOpenChange?.(next);
    if (!next) return;
    setError(null);
    setRefused(null);
    setOutcomeUnknown(false);
    if (!canUseImages && source !== "software") setSource("software");
  }

  const useSoftware = !canUseImages || source === "software";
  const enabledImages = (images.data ?? []).filter((i) => i.enabled);
  const image = entryOf(form.image, enabledImages.map((i) => i.image_ref)) ? form.image : "";

  const resources = computeResourceState({
    cpuInput: form.cpu,
    memoryInput: form.memory,
    storageInput: form.storage,
    memoryTouched,
    selfQuota: self?.quota,
    freeMemory: fleetUsage.data?.freeMemory,
    distributed,
    nodeName: form.nodeName,
    workers,
  });

  const ownerId = resolveOwnerId(showOwner, owner, identity?.user_id, ownerUser?.id);
  const customJar = useSoftware && software.type === "custom";
  const uploadJar = customJar && !!jarFile;
  const jarMissing = customJar && !jarFile;
  useUnsavedGuard(submitting && uploadJar, "upload");
  const blocker = createFormBlocker({
    form,
    software,
    eula,
    useSoftware,
    image,
    staff,
    distributed,
    workers,
    showOwner,
    owner,
    ownerUserPresent: !!ownerUser,
    resources,
  });
  const canSubmit = !submitting && !outcomeUnknown && (!!created || (modeKnown && blocker === null));

  async function submit() {
    const controller = new AbortController();
    upload.current = controller;
    setSubmitting(true);
    setError(null);
    setRefused(null);
    let name = created;
    try {
      name ??= (await createServer()).name;
      if (uploadJar && jarFile && !controller.signal.aborted) {
        setCreated(name);
        setUploaded(0);
        await uploadFile(name, software.jar.trim(), jarFile, {
          overwrite: created !== null,
          onProgress: setUploaded,
          signal: controller.signal,
        });
      }
      if (controller.signal.aborted) return;
      if (start && !jarMissing) await startServer(name);
      if (controller.signal.aborted) return;
      openServer(name);
    } catch (e) {
      if (controller.signal.aborted) return;
      if (name) setError(t("create_server_upload_failed", { error: humanizeError(e) }));
      else showCreateError(e);
    } finally {
      if (!controller.signal.aborted) {
        setSubmitting(false);
        setUploaded(null);
      }
    }
  }

  function createServer() {
    if (self) return api.createMyServer(buildMyServerPayload(form, software, resources, eula));
    return api.createServer(buildAdminServerPayload({ form, distributed, useSoftware, software, image, eula, ownerId, resources }));
  }

  /** A refused start leaves a created server, so its reason is shown over the server's page. */
  async function startServer(name: string) {
    try {
      await api.wake(name);
    } catch (e) {
      toast.error(t("create_server_start_failed", { error: humanizeError(e) }));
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
    const field = refusedField(code);
    if (!field) {
      setError(humanizeError(e));
      return;
    }
    setRefused({ field, value: form[field], message: humanizeError(e) });
    setShowSlugFields(true);
  }

  const quotaFull = !!self && !self.quota.canCreate;
  const quotaSummary = self && resources.limits && resources.quotaUsage
    ? formatSelfQuotaSummary(resources.limits, resources.quotaUsage)
    : null;

  return (
    <Dialog open={open} onOpenChange={openChange}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5" disabled={quotaFull}>
          <Plus className="h-4 w-4" />
          {triggerLabel ?? t("create_server_btn")}
        </Button>
      </DialogTrigger>
      <DialogContent
        className="sm:max-w-2xl"
        onEscapeKeyDown={(e) => { if (submitting) e.preventDefault(); }}
      >
        <DialogHeader>
          <DialogTitle>{t(self ? "self_create_title" : "create_server_title")}</DialogTitle>
          <DialogDescription>{t(resolveDialogDescKey(!!self, canUseImages))}</DialogDescription>
        </DialogHeader>

        <fieldset disabled={!!created} className="grid min-w-0 gap-4">
          {!created && !modeKnown && !modeRead.loading && (
            <RetryNote message={t("create_server_mode_failed")} onRetry={modeRead.reload} />
          )}
          {resources.hostTooSmall && (
            <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-2.5 text-xs text-destructive">
              {t("errors:host_too_small")}
            </p>
          )}
          {quotaSummary && (
            <p className="rounded-md border border-border bg-muted/40 p-2.5 text-xs text-muted-foreground">
              {t(quotaSummary.cpu ? "self_create_quota_cpu" : "self_create_quota", quotaSummary)}
            </p>
          )}

          <ServerIdentityFields
            cfg={cfg}
            displayName={form.displayName}
            name={form.name}
            subdomain={form.subdomain}
            refused={refused}
            slugEditorOpen={showSlugFields}
            onChangeTitle={changeTitle}
            onToggleSlugEditor={() => setShowSlugFields((v) => !v)}
            onChangeName={changeName}
            onChangeSubdomain={changeSubdomain}
          />

          <ServerSourceField
            canUseImages={canUseImages}
            source={source}
            software={software}
            disabled={!!created}
            jarFile={jarFile}
            image={image}
            enabledImages={enabledImages}
            imagesLoading={images.loading}
            imagesError={images.error}
            onSourceChange={(k) => { setSource(k); setError(null); }}
            onSoftwareChange={(next) => { setSoftware(next); setError(null); }}
            onJarFileChange={(file) => { setJarFile(file); setError(null); }}
            onImageChange={(v) => set("image", v)}
            onRetryImages={images.reload}
          />

          {showOwner && (
            <ServerOwnerField
              account={identity?.email}
              canAssignOthers={isOwner}
              owner={owner}
              ownerUser={ownerUser}
              onOwnerChange={(v) => { setOwner(v); setError(null); }}
              onOwnerUserChange={(u) => { setOwnerUser(u); setError(null); }}
            />
          )}

          {staff && distributed && (
            <ServerNodeField
              nodeName={form.nodeName}
              workers={workers}
              loading={nodes.loading}
              error={nodes.error}
              onChange={(v) => set("nodeName", v)}
            />
          )}

          <ServerResourcesFields
            cpu={resources.cpu}
            memory={resources.memory}
            storage={form.storage}
            memoryLeft={resources.memoryLeft}
            storageLeft={resources.storageLeft}
            freeBytes={resources.freeBytes}
            freeMB={resources.freeMB}
            memoryIssue={resources.memoryIssue}
            storageIssue={resources.storageIssue}
            overFree={resources.overFree}
            onCpuChange={(v) => set("cpu", v)}
            onMemoryChange={(v) => { setMemoryTouched(true); set("memory", v); }}
            onStorageChange={(v) => set("storage", v)}
          />
          <ServerPolicyField
            policy={form.autostartPolicy}
            onChange={(v) => { setPolicyTouched(true); set("autostartPolicy", v); }}
          />

          {useSoftware && <WorldSeedField value={form.seed} onChange={(v) => set("seed", v)} />}

          <StartCheckbox checked={start} missing={jarMissing ? t("create_server_start_needs_jar") : null} onChange={setStart} />
          {useSoftware && <EulaCheckbox checked={eula} onChange={(v) => { setEula(v); setError(null); }} />}

          {uploaded !== null && jarFile && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarFile.size) })}
            </p>
          )}
          <InlineError message={outcomeUnknown ? t("create_server_outcome_unknown") : error} />
        </fieldset>

        {!created && blocker && <p className="text-right text-xs text-muted-foreground">{t(blocker)}</p>}
        <ConfirmFooter
          onCancel={() => openChange(false)}
          onConfirm={submit}
          disabled={!canSubmit}
          loading={submitting && !created}
          cancelLabel={t(created ? "create_server_close" : "create_server_cancel")}
          confirmLabel={t(created && !submitting ? "create_server_retry_upload" : "create_server_submit")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}
