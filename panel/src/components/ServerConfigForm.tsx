import { useState, useEffect, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api } from "@/lib/api";
import { SystemSpace } from "@/lib/capabilities";
import { splitImageRef } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { useFeatures } from "@/lib/features";
import { loginOwnerOnly } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import type { AutostartPolicy, FleetServer, IdleAction, Phase, ProgramKind, ServerExtraPort, ServerNotify, ServerSoftware } from "@/lib/types";
import { cn } from "@/lib/utils";
import { quantityGiB } from "@/components/gib.utils";
import { useToast } from "@/components/Toaster";
import {
  applyCommaTagDraft,
  buildServerPatchPayload,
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
import type { ResourceRoom } from "./server-config/resourceRoom.utils";
import { restartHint, savedText } from "./server-config/restart.utils";
import { RuntimeSettingsSection } from "./server-config/RuntimeSettingsSection";
import { ServerConfigFooter } from "./server-config/ServerConfigFooter";
import { InDialog } from "./server-config/SettingsLayout";
import { useServerConfigSave } from "./server-config/useServerConfigSave";
import { useServerForm } from "./server-config/useServerForm";
import { useSoftwareDraft } from "./server-config/useSoftwareDraft";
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
  /** Set for a program, which has neither server software nor players. */
  programKind?: ProgramKind;
  legacyForwarding?: boolean;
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

/** listOwned lists all servers, or all programs, with their owners. */
function listOwned(programs: boolean): Promise<Pick<FleetServer, "name" | "owner" | "owned" | "ownerUnknown">[]> {
  return programs ? api.listPrograms() : api.fleet();
}

function startupHintKey(serverName: string, isOwner: boolean): string {
  if (loginOwnerOnly(serverName, isOwner)) return "edit_startup_owner_only";
  return serverName === SystemSpace.Login ? "edit_startup_login_hint" : "edit_startup_hint";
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
  programKind,
  legacyForwarding = false,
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
  onDirtyChange,
  runContent,
  network,
  resourcesHint,
  room = null,
  usedDisk,
  notifyHint,
}: ServerConfigProps & {
  inDialog?: boolean;
  /** onDone closes the dialog after a save or a cancel. */
  onDone?: () => void;
  /** Reports whether closing now loses edits or interrupts a save. */
  onDirtyChange?: (dirty: boolean) => void;
  /** runContent stands in for the software and image of a server when a program is edited. */
  runContent?: ReactNode;
  /** network adds rows the page manages itself to the network section. */
  network?: ReactNode;
  resourcesHint?: string;
  /** How far memory, storage and CPU can be raised; null while unknown. */
  room?: ResourceRoom | null;
  /** The measured size of the world files in bytes. */
  usedDisk?: number;
  notifyHint?: ReactNode;
}) {
  const currentIdleStop = String(currentIdleStopSeconds);
  const currentMaxCrash = String(currentMaxCrashRestarts);
  const currentStartTimeout = startTimeoutText(currentStartTimeoutSeconds);
  const { t } = useTranslation("servers");
  const toast = useToast();
  const { features } = useFeatures();
  const teamMode = features.mode === "team";
  const isProgram = programKind !== undefined;
  const canEditImage = mode === "admin" && features.customImages && !isProgram;
  const admin = mode === "admin";
  const images = useAsync(() => (canEditImage ? api.listImages() : Promise.resolve([])), [canEditImage]);
  const { isOwner } = useTier();
  const showOwner = isOwner && !systemService && !teamMode;
  const [assignOpen, setAssignOpen] = useState(false);
  const fleet = useAsync(() => (showOwner ? listOwned(isProgram) : Promise.resolve(null)), [showOwner, isProgram]);
  const ownerRow = fleet.data?.find((s) => s.name === serverName);
  const ownerName = ownerRow?.owner ?? "";
  const ownerLabel =
    isProgram && ownerRow && !ownerName
      ? t("programs:owner_platform")
      : resolveOwnerLabel(ownerName, fleet.loading, !!fleet.data, ownerRow?.ownerUnknown, !!ownerRow, t);

  const {
    source, setSource, changingSoftware, setChangingSoftware, software, setSoftware, softwareConfirmed, setSoftwareConfirmed,
    imageConfirmed, setImageConfirmed, eula, setEula, jarFile, setJarFile, resetSoftware,
  } = useSoftwareDraft(serverName, currentImage, currentSoftware);

  const currentMemoryGiB = quantityGiB(currentMemory);
  const currentStorageGiB = quantityGiB(currentStorage);
  const tagsKey = JSON.stringify(currentTags);
  const [tagDraft, setTagDraft] = useState("");
  useEffect(() => setTagDraft(""), [serverName]);
  const { form, stored, setField, discardForm, commitForm, rebaseTags } = useServerForm(serverName, {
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
    notify: currentNotify,
    startTimeout: currentStartTimeout,
  });
  const storedCpu = stored.cpu.trim();

  const drafts = useStartupDraft(serverName, currentExtraPorts);
  const { error, setError, submitting, uploaded, executeSave } = useServerConfigSave(serverName);

  function set<K extends keyof EditServerForm>(k: K, v: EditServerForm[K]) {
    setField(k, v);
    if (k === "image") setImageConfirmed(false);
  }

  function discard() {
    discardForm();
    resetSoftware();
    drafts.discardDrafts();
    setTagDraft("");
    setError(null);
  }

  const enabledImages = (images.data ?? []).filter((i) => i.enabled);
  const { pendingTag, nextTags, tagError, tagsChanged } = evaluateTagDraft(form.tags, tagDraft, tagsKey);
  const state = evaluateServerFormState({
    form,
    systemService,
    isProgram,
    canEditImage,
    source,
    changingSoftware,
    currentSoftware,
    software,
    jarFile,
    currentDisplayName,
    currentPolicy,
    // A save can leave these two as the server had them: a tag at the same digest, or another way to write the same limit.
    currentImage: stored.image,
    currentCpu: storedCpu,
    currentMemoryGiB,
    currentStorageGiB,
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
  const dirty = state.hasChanges || submitting;
  useUnsavedGuard(dirty, submitting ? "save" : "changes");
  useEffect(() => onDirtyChange?.(dirty), [dirty, onDirtyChange]);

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
      currentCpu: storedCpu,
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
      settingsBase: drafts.settingsBase,
    });
    if (state.canSubmit && tagsChanged) {
      set("tags", nextTags);
      setTagDraft("");
    }
    await executeSave({
      canSubmit: state.canSubmit,
      tagsChanged,
      nextTags,
      tagsBase: stored.tags,
      jarUpload: state.jarUpload,
      jarPath: software.jar.trim(),
      admin,
      payload,
      guard: {
        base: { ...drafts.settingsBase, tags: stored.tags },
        edited: {
          ...drafts.startupChanges,
          ...(drafts.extraPortsChanged ? { extraPorts: drafts.extraPorts } : {}),
          ...(tagsChanged ? { tags: nextTags } : {}),
        },
        readStartup: drafts.currentStartup !== null,
        onLatest: (tags, extraPorts, startup) => {
          rebaseTags(tags);
          drafts.rebaseDrafts(extraPorts, startup);
        },
      },
      onCommitted: () => {
        commitForm({ ...form, tags: nextTags });
        drafts.commitDrafts();
        resetSoftware();
        toast.success(savedText(serverName, currentPhase, state.restarts, t));
      },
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
          onChangeTagDraft={(value, composing) => {
            const applied = composing ? null : applyCommaTagDraft(form.tags, value);
            if (applied?.nextTags) set("tags", applied.nextTags);
            setTagDraft(applied?.nextDraft ?? value);
          }}
          onAddPendingTag={() => {
            if (pendingTag === "" || tagError !== null) return;
            set("tags", nextTags);
            setTagDraft("");
          }}
          pendingTag={pendingTag}
          tagError={tagError}
          runContent={runContent}
          canEditImage={canEditImage}
          source={source}
          onSourceChange={setSource}
          onChangingSoftwareChange={setChangingSoftware}
          currentSoftware={currentSoftware}
          legacyForwarding={legacyForwarding}
          pickingSoftware={state.pickingSoftware}
          software={software}
          onSoftwareChange={setSoftware}
          jarFile={jarFile}
          onJarFileChange={(file) => { setJarFile(file); setError(null); }}
          softwareIncomplete={state.softwareIncomplete}
          softwareMoves={state.softwareMoves}
          softwareConfirmed={softwareConfirmed}
          onSoftwareConfirmedChange={setSoftwareConfirmed}
          eula={eula}
          onEulaChange={setEula}
          currentImage={currentImage}
          pinnedBuild={splitImageRef(currentImage).short}
          imagesLoading={images.loading}
          imagesError={images.error}
          onRetryImages={images.reload}
          enabledImages={enabledImages}
          imageChanged={state.imageChanged}
          imageConfirmed={imageConfirmed}
          onImageConfirmedChange={setImageConfirmed}
        />

        <RuntimeSettingsSection
          systemService={systemService}
          isProgram={isProgram}
          form={form}
          onSetField={set}
          memoryChanged={state.memoryChanged}
          memoryOk={state.memoryOk}
          storageChanged={state.storageChanged}
          storageOk={state.storageOk}
          cpuOk={state.cpuOk}
          policies={policyOptions(t)}
          idleOn={form.idleStop !== "0"}
          currentIdleStop={currentIdleStop}
          playerCountUnknown={playerCountUnknown}
          maxCrashChanged={state.maxCrashChanged}
          maxCrash={state.maxCrash}
          startTimeoutOk={!state.startTimeoutChanged || state.startTimeout !== null}
          resourcesHint={resourcesHint}
          room={room}
          usedDisk={usedDisk}
          notifyHint={notifyHint}
        />

        <NetworkAndStartupSection
          inDialog={inDialog}
          startupHint={t(startupHintKey(serverName, isOwner))}
          startupLocked={loginOwnerOnly(serverName, isOwner)}
          programKind={programKind}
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
          onToggleStartupOpen={drafts.toggleStartup}
          currentStartupDraft={drafts.currentStartup?.draft ?? null}
          startupLoading={drafts.startupLoading}
          startupError={drafts.startupError}
          onLoadStartup={drafts.loadStartup}
          onSetStartupField={drafts.setStartupField}
        />

        <ServerConfigFooter
          inDialog={inDialog}
          restartHint={restartHint(serverName, currentPhase, state.restarts, t)}
          uploaded={uploaded}
          jarUploadSize={state.jarUpload?.size ?? null}
          error={error}
          blocker={state.blocker}
          canSubmit={state.canSubmit}
          submitting={submitting}
          hasChanges={state.hasChanges}
          onDone={onDone}
          onDiscard={discard}
          onSubmit={() => void submit()}
        />
      </div>
    </InDialog.Provider>
  );
}
