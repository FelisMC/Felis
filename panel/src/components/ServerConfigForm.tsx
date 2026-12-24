import { useState, useEffect, useCallback, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api } from "@/lib/api";
import { splitImageRef } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { useFeatures } from "@/lib/features";
import { loginOwnerOnly } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import type { AutostartPolicy, IdleAction, Phase, ServerExtraPort, ServerNotify, ServerSoftware } from "@/lib/types";
import { cn } from "@/lib/utils";
import { quantityGiB } from "@/components/gib.utils";
import { EMPTY_SOFTWARE, type SoftwareChoice } from "@/components/software.utils";
import {
  applyCommaTagDraft,
  buildServerPatchPayload,
  choiceOf,
  DEFAULT_NOTIFY,
  evaluateServerFormState,
  evaluateTagDraft,
  NO_TAGS,
  policyOptions,
  resolveOwnerLabel,
  startTimeoutText,
  type EditServerForm,
} from "./server-config/config.utils";
import { GeneralAndSoftwareSection } from "./server-config/GeneralAndSoftwareSection";
import { NetworkAndStartupSection } from "./server-config/NetworkAndStartupSection";
import { RuntimeSettingsSection } from "./server-config/RuntimeSettingsSection";
import { ServerConfigFooter } from "./server-config/ServerConfigFooter";
import { InDialog } from "./server-config/SettingsLayout";
import { useServerConfigSave } from "./server-config/useServerConfigSave";
import { useStartupDraft } from "./server-config/useStartupDraft";

export interface ServerConfigProps {
  serverName: string;
  systemService?: boolean;
  currentDisplayName?: string;
  currentTags?: string[];
  currentPhase?: Phase;
  currentPolicy?: AutostartPolicy;
  currentImage?: string;
  currentMemory?: string;
  currentStorage?: string;
  currentCpu?: string;
  currentIdleStopSeconds?: number;
  currentIdleAction?: IdleAction;
  /** The operator cannot read the player count, so idle stop is paused. */
  playerCountUnknown?: boolean;
  /** What the server runs from the runtime image; absent for a server image. */
  currentSoftware?: ServerSoftware;
  currentResume?: boolean;
  currentCrashRestart?: boolean;
  currentMaxCrashRestarts?: number;
  currentNotify?: ServerNotify;
  currentStartTimeoutSeconds?: number;
  currentExtraPorts?: ServerExtraPort[];
  currentExtraPortsPending?: boolean;
  /** owner edits a server of the caller's own (PATCH /me/servers/{name}), without an image and within their quota; admin is the staff patch. */
  mode?: "admin" | "owner";
  onUpdated: () => void;
}

/** ServerConfigForm edits a server's parameters in place: on the settings page with a save bar, or inside a dialog with its footer. */
export function ServerConfigForm({
  serverName,
  systemService = false,
  currentDisplayName = "",
  currentTags = NO_TAGS,
  currentPhase,
  currentPolicy = "ownerOnly",
  currentImage = "",
  currentMemory = "",
  currentStorage = "",
  currentCpu = "",
  currentIdleStopSeconds = 0,
  currentIdleAction = "hibernate",
  playerCountUnknown = false,
  currentSoftware,
  currentResume = true,
  currentCrashRestart = true,
  currentMaxCrashRestarts = 3,
  currentNotify = DEFAULT_NOTIFY,
  currentStartTimeoutSeconds = 300,
  currentExtraPorts,
  currentExtraPortsPending = false,
  mode = "admin",
  onUpdated,
  inDialog = false,
  onDone,
  network,
}: ServerConfigProps & {
  inDialog?: boolean;
  /** onDone closes the dialog after a save or a cancel. */
  onDone?: () => void;
  /** network adds rows the page manages itself to the network section. */
  network?: ReactNode;
}) {
  const currentIdleStop = String(currentIdleStopSeconds);
  const currentMaxCrash = String(currentMaxCrashRestarts);
  const currentStartTimeout = startTimeoutText(currentStartTimeoutSeconds);
  const { started: notifyStarted, stopped: notifyStopped, problems: notifyProblems } = currentNotify;
  const { t } = useTranslation("servers");
  const { features } = useFeatures();
  const teamMode = features.mode === "team";
  const canEditImage = mode === "admin" && features.customImages;
  const admin = mode === "admin";
  const images = useAsync(() => (canEditImage ? api.listImages() : Promise.resolve([])), [canEditImage]);
  const { isOwner } = useTier();
  const showOwner = isOwner && !systemService && !teamMode;
  const [assignOpen, setAssignOpen] = useState(false);
  const fleet = useAsync(() => (showOwner ? api.fleet() : Promise.resolve(null)), [showOwner]);
  const ownerRow = fleet.data?.find((s) => s.name === serverName);
  const ownerName = ownerRow?.owner ?? "";
  const ownerLabel = resolveOwnerLabel(ownerName, fleet.loading, !!fleet.data, ownerRow?.ownerUnknown, !!ownerRow, t);

  const [source, setSource] = useState<"software" | "image">(currentSoftware ? "software" : "image");
  const [changingSoftware, setChangingSoftware] = useState(false);
  const [software, setSoftware] = useState<SoftwareChoice>(choiceOf(currentSoftware));
  const [softwareConfirmed, setSoftwareConfirmed] = useState(false);
  const [eula, setEula] = useState(false);
  const [jarFile, setJarFile] = useState<File | null>(null);

  const currentMemoryGiB = quantityGiB(currentMemory);
  const currentStorageGiB = quantityGiB(currentStorage);
  const tagsKey = JSON.stringify(currentTags);
  const [tagDraft, setTagDraft] = useState("");
  const [form, setForm] = useState<EditServerForm>({
    displayName: currentDisplayName,
    tags: currentTags,
    autostartPolicy: currentPolicy,
    image: currentImage,
    memory: currentMemoryGiB,
    storage: currentStorageGiB,
    cpu: currentCpu,
    idleStop: currentIdleStop,
    idleAction: currentIdleAction,
    resume: currentResume,
    crashRestart: currentCrashRestart,
    maxCrash: currentMaxCrash,
    notify: { started: notifyStarted, stopped: notifyStopped, problems: notifyProblems },
    startTimeout: currentStartTimeout,
  });
  const [imageConfirmed, setImageConfirmed] = useState(false);

  const drafts = useStartupDraft(serverName, currentExtraPorts);
  const { error, setError, submitting, uploaded, executeSave } = useServerConfigSave(serverName);

  const softwareKey = currentSoftware ? JSON.stringify(choiceOf(currentSoftware)) : "";
  const resetForm = useCallback(() => {
    setForm({
      displayName: currentDisplayName,
      tags: JSON.parse(tagsKey) as string[],
      autostartPolicy: currentPolicy,
      image: currentImage,
      memory: currentMemoryGiB,
      storage: currentStorageGiB,
      cpu: currentCpu,
      idleStop: currentIdleStop,
      idleAction: currentIdleAction,
      resume: currentResume,
      crashRestart: currentCrashRestart,
      maxCrash: currentMaxCrash,
      notify: { started: notifyStarted, stopped: notifyStopped, problems: notifyProblems },
      startTimeout: currentStartTimeout,
    });
    setTagDraft("");
    setError(null);
    setImageConfirmed(false);
    setSource(softwareKey ? "software" : "image");
    setChangingSoftware(false);
    setSoftware(softwareKey ? (JSON.parse(softwareKey) as SoftwareChoice) : EMPTY_SOFTWARE);
    setSoftwareConfirmed(false);
    setEula(false);
    setJarFile(null);
  }, [
    currentDisplayName, tagsKey, currentPolicy, currentImage, currentMemoryGiB, currentStorageGiB,
    currentCpu, currentIdleStop, currentIdleAction, softwareKey, currentResume, currentCrashRestart,
    currentMaxCrash, notifyStarted, notifyStopped, notifyProblems, currentStartTimeout, setError,
  ]);
  useEffect(() => resetForm(), [resetForm]);

  function set<K extends keyof EditServerForm>(k: K, v: EditServerForm[K]) {
    setForm((f) => ({ ...f, [k]: v }));
    if (k === "image") setImageConfirmed(false);
  }

  const enabledImages = (images.data ?? []).filter((i) => i.enabled);
  const { pendingTag, nextTags, tagError, tagsChanged } = evaluateTagDraft(form.tags, tagDraft, tagsKey);
  const state = evaluateServerFormState({
    form,
    systemService,
    canEditImage,
    source,
    changingSoftware,
    currentSoftware,
    software,
    jarFile,
    currentDisplayName,
    currentPolicy,
    currentImage,
    currentMemoryGiB,
    currentStorageGiB,
    currentCpu,
    currentIdleStop,
    currentIdleAction,
    currentResume,
    currentCrashRestart,
    currentMaxCrash,
    currentNotify,
    currentStartTimeout,
    tagsChanged,
    tagError,
    extraPortsChanged: drafts.extraPortsChanged,
    extraPortsOk: drafts.extraPortsOk,
    startupChanges: drafts.startupChanges,
    submitting,
    imageConfirmed,
    softwareConfirmed,
    eula,
  });
  useUnsavedGuard(!inDialog && state.hasChanges);

  async function submit() {
    const payload = buildServerPatchPayload({
      form,
      systemService,
      displayName: state.displayName,
      currentDisplayName,
      currentPolicy,
      imageChanged: state.imageChanged,
      imageConfirmed,
      softwareChanged: state.softwareChanged,
      softwareMoves: state.softwareMoves,
      currentSoftware,
      software,
      eula,
      memoryChanged: state.memoryChanged,
      memoryGiB: state.memoryGiB,
      storageChanged: state.storageChanged,
      storageGiB: state.storageGiB,
      cpu: state.cpu,
      currentCpu,
      currentIdleStop,
      currentIdleAction,
      currentResume,
      currentCrashRestart,
      maxCrashChanged: state.maxCrashChanged,
      maxCrash: state.maxCrash,
      startTimeoutChanged: state.startTimeoutChanged,
      startTimeout: state.startTimeout,
      notifyChanges: state.notifyChanges,
      extraPortsChanged: drafts.extraPortsChanged,
      extraPorts: drafts.extraPorts,
      startupChanges: drafts.startupChanges,
    });
    await executeSave({
      canSubmit: state.canSubmit,
      tagsChanged,
      nextTags,
      jarUpload: state.jarUpload,
      jarPath: software.jar.trim(),
      admin,
      payload,
      onCommitted: drafts.commitDrafts,
      onDone,
      onUpdated,
    });
  }

  return (
    <InDialog.Provider value={inDialog}>
      <div className={cn("grid", inDialog ? "gap-5" : "gap-6")}>
        <GeneralAndSoftwareSection
          serverName={serverName}
          systemService={systemService}
          admin={admin}
          showOwner={showOwner}
          ownerLabel={ownerLabel}
          ownerName={ownerName}
          currentDisplayName={currentDisplayName}
          assignOpen={assignOpen}
          onAssignOpenChange={setAssignOpen}
          onAssigned={() => { fleet.reload(); onUpdated(); }}
          form={form}
          onSetField={set}
          tagDraft={tagDraft}
          onChangeTagDraft={(value) => {
            const applied = applyCommaTagDraft(form.tags, value);
            if (applied.nextTags) set("tags", applied.nextTags);
            setTagDraft(applied.nextDraft);
          }}
          onAddPendingTag={() => {
            if (pendingTag === "" || tagError !== null) return;
            set("tags", nextTags);
            setTagDraft("");
          }}
          pendingTag={pendingTag}
          tagError={tagError}
          canEditImage={canEditImage}
          source={source}
          onSourceChange={setSource}
          onChangingSoftwareChange={setChangingSoftware}
          currentSoftware={currentSoftware}
          pickingSoftware={state.pickingSoftware}
          software={software}
          onSoftwareChange={setSoftware}
          jarFile={jarFile}
          onJarFileChange={(file) => { setJarFile(file); setError(null); }}
          softwareMoves={state.softwareMoves}
          softwareConfirmed={softwareConfirmed}
          onSoftwareConfirmedChange={setSoftwareConfirmed}
          eula={eula}
          onEulaChange={setEula}
          currentImage={currentImage}
          pinnedBuild={splitImageRef(currentImage).short}
          imagesLoading={images.loading}
          enabledImages={enabledImages}
          imageChanged={state.imageChanged}
          imageConfirmed={imageConfirmed}
          onImageConfirmedChange={setImageConfirmed}
        />

        <RuntimeSettingsSection
          systemService={systemService}
          form={form}
          onSetField={set}
          memoryChanged={state.memoryChanged}
          memoryOk={state.memoryOk}
          storageChanged={state.storageChanged}
          storageOk={state.storageOk}
          cpuOk={state.cpuOk}
          policies={policyOptions(t, teamMode)}
          idleOn={form.idleStop !== "0"}
          currentIdleStop={currentIdleStop}
          playerCountUnknown={playerCountUnknown}
          maxCrashChanged={state.maxCrashChanged}
          maxCrash={state.maxCrash}
          startTimeoutOk={!state.startTimeoutChanged || state.startTimeout !== null}
        />

        <NetworkAndStartupSection
          inDialog={inDialog}
          startupLocked={loginOwnerOnly(serverName, isOwner)}
          network={network}
          submitting={submitting}
          portsId={drafts.portsId}
          currentExtraPorts={currentExtraPorts}
          currentExtraPortsPending={currentExtraPortsPending}
          currentPortsDraft={drafts.currentPorts?.draft ?? null}
          extraPortsChanged={drafts.extraPortsChanged}
          extraPortsOk={drafts.extraPortsOk}
          onSetPortDraft={drafts.setPortDraft}
          startupId={drafts.startupId}
          startupOpen={drafts.startupOpen}
          onToggleStartupOpen={() => {
            drafts.setStartupOpen(!drafts.startupOpen);
            if (!drafts.startupOpen && !drafts.currentStartup) void drafts.loadStartup();
          }}
          currentStartupDraft={drafts.currentStartup?.draft ?? null}
          startupLoading={drafts.startupLoading}
          startupError={drafts.startupError}
          onLoadStartup={drafts.loadStartup}
          onSetStartupField={drafts.setStartupField}
        />

        <ServerConfigFooter
          inDialog={inDialog}
          appliesAtRestart={
            drafts.launchChanged ||
            state.memoryChanged ||
            state.cpu !== currentCpu ||
            state.softwareChanged ||
            !!state.jarUpload ||
            state.imageChanged ||
            form.idleAction !== currentIdleAction
          }
          currentPhase={currentPhase}
          uploaded={uploaded}
          jarUploadSize={state.jarUpload?.size ?? null}
          error={error}
          canSubmit={state.canSubmit}
          submitting={submitting}
          hasChanges={state.hasChanges}
          onDone={onDone}
          onDiscard={() => { resetForm(); drafts.discardDrafts(); }}
          onSubmit={() => void submit()}
        />
      </div>
    </InDialog.Provider>
  );
}
