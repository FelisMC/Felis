import { useState } from "react";
import { Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { EulaCheckbox } from "@/components/SoftwarePicker";
import { entryOf } from "@/components/image.utils";
import { EMPTY_SOFTWARE, type SoftwareChoice } from "@/components/software.utils";
import { uploadFile } from "@/components/files/uploadFile";
import { api, humanizeError } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { formatBytes } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import { isDistributedConfig } from "@/lib/capabilities";
import type { RuntimeConfig } from "@/lib/config";
import { deriveServerSlug, serverNameIssue } from "@/lib/naming";
import { useTier } from "@/lib/tier";
import type { AutostartPolicy, ServerQuota } from "@/lib/types";
import { InlineError } from "@/components/MessageLine";
import { UserPicker, type AssignUser } from "@/components/AssignServerDialog";
import { ServerIdentityFields } from "./create-server/ServerIdentityFields";
import { ServerResourcesFields } from "./create-server/ServerResourcesFields";
import { ServerSourceField } from "./create-server/ServerSourceField";
import {
  buildAdminServerPayload,
  buildMyServerPayload,
  computeResourceState,
  createInitialForm,
  defaultPolicy,
  formatSelfQuotaSummary,
  createFormBlocker,
  resolveDialogDescKey,
  resolveOwnerId,
  type CreateServerForm,
  type OwnerChoice,
} from "./create-server/createServer.utils";

interface Props {
  cfg: RuntimeConfig;
  onCreated: () => void;
  onOpenChange?: (open: boolean) => void;
  self?: { quota: ServerQuota };
  triggerLabel?: string;
}

export function CreateServerDialog({ cfg, onCreated, onOpenChange, self, triggerLabel }: Props) {
  const { t } = useTranslation("servers");
  const { features } = useFeatures();
  const teamMode = features.mode === "team";
  const staff = !self;
  const canUseImages = staff && features.customImages;
  const showOwner = staff && !teamMode;

  const [open, setOpen] = useState(false);
  const [source, setSource] = useState<"software" | "image">("software");
  const images = useAsync(() => (open && canUseImages ? api.listImages() : Promise.resolve(null)), [open, canUseImages]);
  const distributed = isDistributedConfig(cfg);
  const nodes = useAsync(() => (open && staff && distributed ? api.nodes() : Promise.resolve(null)), [open, staff, distributed]);
  const workers = (nodes.data ?? []).filter((n) => n.role === "worker" && n.ready && n.approved);
  const fleetUsage = useAsync(() => (open && staff ? api.fleetUsage({ freeMemory: true }) : Promise.resolve(null)), [open, staff]);
  const { identity, isOwner } = useTier();

  const [form, setForm] = useState<CreateServerForm>(() => createInitialForm(staff, teamMode));
  const [slugTouched, setSlugTouched] = useState(false);
  const [subTouched, setSubTouched] = useState(false);
  const [showSlugFields, setShowSlugFields] = useState(false);
  const [policyTouched, setPolicyTouched] = useState(false);
  const [memoryTouched, setMemoryTouched] = useState(false);
  const [owner, setOwner] = useState<OwnerChoice>("me");
  const [ownerUser, setOwnerUser] = useState<AssignUser | null>(null);
  const [software, setSoftware] = useState<SoftwareChoice>(EMPTY_SOFTWARE);
  const [eula, setEula] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [jarFile, setJarFile] = useState<File | null>(null);
  const [created, setCreated] = useState<string | null>(null);
  const [uploaded, setUploaded] = useState<number | null>(null);

  function set<K extends keyof CreateServerForm>(k: K, v: CreateServerForm[K]) {
    setForm((f) => ({ ...f, [k]: v }));
    setError(null);
  }

  function changeTitle(value: string) {
    const derived = deriveServerSlug(value);
    if (value.trim() !== "" && !slugTouched && (derived === "" || serverNameIssue(derived) === "reserved")) {
      setShowSlugFields(true);
    }
    setForm((f) => ({
      ...f,
      displayName: value,
      name: slugTouched ? f.name : derived,
      subdomain: subTouched ? f.subdomain : derived,
    }));
    setError(null);
  }

  function reset() {
    setForm((f) => ({
      ...f,
      name: "",
      subdomain: "",
      displayName: "",
      cpu: null,
      autostartPolicy: defaultPolicy(!staff, teamMode),
    }));
    setSlugTouched(false);
    setSubTouched(false);
    setShowSlugFields(false);
    setPolicyTouched(false);
    setSoftware(EMPTY_SOFTWARE);
    setEula(false);
    setJarFile(null);
    setCreated(null);
  }

  function openChange(next: boolean) {
    if (!next && submitting) return;
    setOpen(next);
    onOpenChange?.(next);
    if (next) {
      setError(null);
      if (!policyTouched) {
        setForm((f) => ({ ...f, autostartPolicy: defaultPolicy(!staff, teamMode) }));
      }
      if (!canUseImages && source !== "software") setSource("software");
    } else if (created) {
      reset();
      onCreated();
    }
  }

  const useSoftware = !canUseImages || source === "software";
  const enabledImages = (images.data ?? []).filter((i) => i.enabled);
  const image = entryOf(form.image, enabledImages.map((i) => i.image_ref)) ? form.image : "";
  const nameIssue = serverNameIssue(form.name);
  const subdomainIssue = serverNameIssue(form.subdomain);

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
  const uploadJar = useSoftware && software.type === "custom" && !!jarFile;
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
  const canSubmit = !submitting && (!!created || (blocker === null && !resources.hostTooSmall));

  async function submit() {
    setSubmitting(true);
    setError(null);
    let name = created;
    try {
      if (!name) {
        await createServer();
        name = form.name;
      }
      if (uploadJar && jarFile) {
        setCreated(name);
        setUploaded(0);
        await uploadFile(name, software.jar.trim(), jarFile, { onProgress: setUploaded });
      }
      setOpen(false);
      onOpenChange?.(false);
      reset();
      onCreated();
    } catch (e) {
      setError(name ? t("create_server_upload_failed", { error: humanizeError(e) }) : humanizeError(e));
    } finally {
      setSubmitting(false);
      setUploaded(null);
    }
  }

  async function createServer() {
    if (self) {
      await api.createMyServer(buildMyServerPayload(form, software, resources, eula));
    } else {
      await api.createServer(
        buildAdminServerPayload({ form, distributed, useSoftware, software, image, eula, ownerId, resources }),
      );
    }
  }

  const quotaFull = !!self && !self.quota.canCreate;
  const quotaSummary = self && resources.limits && resources.quotaUsage
    ? formatSelfQuotaSummary(resources.limits, resources.quotaUsage)
    : null;
  const ownerMeLabel = identity?.email
    ? t("create_server_owner_me_named", { account: identity.email })
    : t("create_server_owner_me");

  return (
    <Dialog open={open} onOpenChange={openChange}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5" disabled={quotaFull}>
          <Plus className="h-4 w-4" />
          {triggerLabel ?? t("create_server_btn")}
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(self ? "self_create_title" : "create_server_title")}</DialogTitle>
          <DialogDescription>{t(resolveDialogDescKey(!!self, canUseImages))}</DialogDescription>
        </DialogHeader>

        <fieldset disabled={!!created} className="grid min-w-0 gap-4">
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
            nameIssue={nameIssue}
            subdomainIssue={subdomainIssue}
            slugEditorOpen={showSlugFields}
            onChangeTitle={changeTitle}
            onTitleBlur={() => {
              if (form.displayName.trim() !== "" && (nameIssue !== null || subdomainIssue !== null)) {
                setShowSlugFields(true);
              }
            }}
            onToggleSlugEditor={() => setShowSlugFields((v) => !v)}
            onChangeName={(v) => {
              setSlugTouched(true);
              setForm((f) => ({ ...f, name: v, subdomain: subTouched ? f.subdomain : v }));
              setError(null);
            }}
            onChangeSubdomain={(v) => {
              setSubTouched(true);
              set("subdomain", v);
            }}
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
            <div className="grid gap-2">
              <Label htmlFor="cs-owner">{t("create_server_owner")}</Label>
              <Select value={owner} onValueChange={(v) => { setOwner(v as OwnerChoice); setError(null); }}>
                <SelectTrigger id="cs-owner" aria-describedby="cs-owner-hint"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="me">{ownerMeLabel}</SelectItem>
                  {isOwner && <SelectItem value="other">{t("create_server_owner_other")}</SelectItem>}
                  <SelectItem value="none">{t("create_server_owner_none")}</SelectItem>
                </SelectContent>
              </Select>
              {owner === "other" && (
                <UserPicker
                  exclude={identity?.email}
                  picked={ownerUser}
                  onPick={(u) => { setOwnerUser(u); setError(null); }}
                />
              )}
              <p id="cs-owner-hint" className="text-xs text-muted-foreground">
                {t(owner === "none" ? "create_server_owner_none_hint" : "create_server_owner_hint")}
              </p>
            </div>
          )}

          {staff && distributed && (
            <div className="grid gap-2">
              <Label htmlFor="cs-node">{t("node")}</Label>
              <Select value={form.nodeName} onValueChange={(v) => set("nodeName", v)}>
                <SelectTrigger id="cs-node"><SelectValue placeholder={t("node_choose")} /></SelectTrigger>
                <SelectContent>
                  {workers.map((n) => <SelectItem key={n.name} value={n.name}>{n.name}</SelectItem>)}
                </SelectContent>
              </Select>
              {!!nodes.error && <InlineError message={humanizeError(nodes.error)} />}
              {!nodes.loading && !nodes.error && workers.length === 0 && (
                <p className="text-xs text-muted-foreground">{t("node_none")}</p>
              )}
            </div>
          )}

          <ServerResourcesFields
            cpu={resources.cpu}
            memory={resources.memory}
            storage={form.storage}
            autostartPolicy={form.autostartPolicy}
            teamMode={teamMode}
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
            onPolicyChange={(v: AutostartPolicy) => { setPolicyTouched(true); set("autostartPolicy", v); }}
          />

          {useSoftware && <EulaCheckbox checked={eula} onChange={(v) => { setEula(v); setError(null); }} />}

          {uploaded !== null && jarFile && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarFile.size) })}
            </p>
          )}
          <InlineError message={error} />
        </fieldset>

        {!created && blocker && <p className="text-right text-xs text-muted-foreground">{t(blocker)}</p>}
        <ConfirmFooter
          onCancel={() => openChange(false)}
          onConfirm={submit}
          disabled={!canSubmit}
          loading={submitting}
          cancelLabel={t(created ? "create_server_close" : "create_server_cancel")}
          confirmLabel={t(created ? "create_server_retry_upload" : "create_server_submit")}
          confirmVariant="default"
        />
      </DialogContent>
    </Dialog>
  );
}
