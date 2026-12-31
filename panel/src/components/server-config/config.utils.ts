import type { TFunction } from "i18next";
import { EMPTY_SOFTWARE,LOADERS, softwareReady, softwareRequest, type SoftwareChoice } from "@/components/software.utils";
import { gibQuantity, isWholeGiB, parseGiB } from "@/components/gib.utils";
import { imageReady } from "@/components/image.utils";
import { MIN_PROGRAM_MEMORY_GIB } from "@/components/programs/program.utils";
import type { api } from "@/lib/api";
import { rebase, sameValue } from "@/lib/rebase";
import { MAX_SERVER_TAGS, mergeTags, tagIssue } from "@/lib/tags";
import type {
  AutostartPolicy,
  IdleAction,
  ProgramKind,
  ServerExtraPort,
  ServerNotify,
  ServerSettingsBase,
  ServerSoftware,
  ServerStartupSettings,
} from "@/lib/types";
import { restartLabels } from "./restart.utils";

/** cpuValid accepts cores down to a thousandth ("2", "1.5"), millicores ("500m") or empty for no limit. */
function cpuValid(cpu: string): boolean {
  if (cpu === "") return true;
  const m = /^(\d+(?:\.\d{1,3})?)(m?)$/.exec(cpu);
  return m !== null && Number(m[1]) > 0 && (m[2] === "" || !m[1].includes("."));
}

/** Idle auto-stop presets in seconds once it is on; the server default is 600. */
export const IDLE_OPTIONS = ["300", "600", "900", "1800", "3600", "7200"];
export const DEFAULT_IDLE_STOP = "600";

/** idleLabel renders an idle-stop duration the way a person says it. */
export function idleLabel(t: TFunction,seconds: number): string {
  if (seconds <= 0) return t("idle_stop_never");
  if (seconds % 3600 === 0) return t("idle_stop_hours", { count: seconds / 3600 });
  if (seconds % 60 === 0) return t("idle_stop_minutes", { count: seconds / 60 });
  return t("idle_stop_seconds", { count: seconds });
}

export function policyOptions(t: (key: string) => string): { value: AutostartPolicy; label: string }[] {
  return [
    { value: "ownerOnly", label: t("create_server_policy_owner") },
    { value: "public", label: t("create_server_policy_public") },
    { value: "allowlist", label: t("create_server_policy_allowlist") },
  ];
}

export interface EditServerForm {
  displayName: string;
  tags: string[];
  autostartPolicy: AutostartPolicy;
  image: string;
  memory: string;
  storage: string;
  cpu: string;
  /** Idle auto-stop seconds as a Select value; "0" is Never. */
  idleStop: string;
  idleAction: IdleAction;
  resume: boolean;
  crashRestart: boolean;
  maxCrash: string;
  notify: ServerNotify;
  /** Whole minutes as typed. */
  startTimeout: string;
}

/** rebaseForm takes over newly stored values for every field the user has not edited. */
export function rebaseForm(form: EditServerForm, stored: EditServerForm, next: EditServerForm): EditServerForm {
  return { ...rebase(form, stored, next), notify: rebase(form.notify, stored.notify, next.notify) };
}

/** rebaseStored keeps the tags an edit started from, so a save can tell whether somebody else changed them. */
export function rebaseStored(form: EditServerForm, stored: EditServerForm, next: EditServerForm): EditServerForm {
  const tagsEdited = !sameValue(form.tags, stored.tags) && !sameValue(form.tags, next.tags);
  return tagsEdited ? { ...next, tags: stored.tags } : next;
}

export const MAX_CRASH_RESTARTS = 20;
export const MAX_START_TIMEOUT_MINUTES = 60;

/** startTimeoutText shows seconds as minutes with at most one decimal. */
export function startTimeoutText(seconds: number): string {
  return String(Math.round(seconds / 6) / 10);
}

function countUpTo(text: string, max: number): number | null {
  const n = Number(text.trim());
  return /^\d+$/.test(text.trim()) && n >= 1 && n <= max ? n : null;
}

export const DEFAULT_NOTIFY: ServerNotify = { started: false, stopped: false, problems: true };
export const NO_TAGS: string[] = [];
export const NOTIFY_KEYS = ["problems", "started", "stopped"] as const;
export const STARTUP_KEYS = ["java_flags", "args", "env", "stop_commands"] as const;
export const STARTUP_LISTS = [
  { key: "java_flags", max: 128 },
  { key: "args", max: 128 },
  { key: "stop_commands", max: 16 },
] as const;
/** startupLists names the argument lists that apply to a server, or to a program of the given kind. */
export function startupLists(program?: ProgramKind) {
  if (!program) return STARTUP_LISTS;
  return STARTUP_LISTS.filter(({ key }) => key === "args" || (key === "java_flags" && program === "jar"));
}

export const MAX_EXTRA_PORTS = 5;
export type ExtraPortDraft = { protocol: ServerExtraPort["protocol"]; port: string };

/** choiceOf turns a server's software into the picker's value. */
export function choiceOf(s?: ServerSoftware): SoftwareChoice {
  if (!s) return EMPTY_SOFTWARE;
  return { type: s.type, minecraftVersion: s.minecraftVersion ?? "", build: s.build ?? "", java: s.java, jar: s.jar ?? "" };
}

/** softwareSummary names a server's software the way the panel lists it. */
export function softwareSummary(
  t: TFunction,
  s: Pick<ServerSoftware, "type" | "minecraftVersion" | "build" | "jar">,
): string {
  const name = t(`software_type_${s.type}`);
  if (s.type === "custom") return s.jar ? `${name} · ${s.jar}` : name;
  const build = s.build && t(LOADERS.includes(s.type) ? "software_summary_loader" : "software_summary_build", { id: s.build });
  return [name, s.minecraftVersion, build].filter(Boolean).join(" ");
}

export function forwardingLabelKey(legacyForwarding: boolean, software?: ServerSoftware): string {
  if (legacyForwarding) return "forwarding_legacy";
  return software?.forwarding === "none" ? "software_identity_none_badge" : "forwarding_modern";
}

export function extraPortsValid(extraPorts: ServerExtraPort[]): boolean {
  if (extraPorts.length > MAX_EXTRA_PORTS) return false;
  const portsOk = extraPorts.every(
    ({ protocol, port }) =>
      Number.isInteger(port) && port >= 1 && port <= 65535 && !(protocol === "TCP" && [25565, 25575].includes(port)),
  );
  if (!portsOk) return false;
  return new Set(extraPorts.map(({ protocol, port }) => `${protocol}:${port}`)).size === extraPorts.length;
}

export function evaluateTagDraft(formTags: string[], tagDraft: string, tagsKey: string) {
  const pendingTag = tagDraft.trim();
  const pendingIssue = pendingTag === "" ? null : tagIssue(pendingTag);
  const nextTags = pendingTag !== "" && pendingIssue === null ? mergeTags(formTags, [pendingTag]) : formTags;
  const tagError = pendingIssue ?? (nextTags.length > MAX_SERVER_TAGS ? "full" : null);
  const tagsChanged = tagError === null && JSON.stringify(nextTags) !== tagsKey;
  return { pendingTag, nextTags, tagError, tagsChanged };
}

/** What keeps the form from being saved, in the order the fields appear. */
const SETTINGS_BLOCKERS = [
  "edit_blocker_tags",
  "edit_server_software_incomplete",
  "edit_blocker_software_confirm",
  "create_blocker_eula",
  "create_blocker_image",
  "edit_blocker_image_confirm",
  "create_blocker_resources",
  "edit_blocker_running",
  "edit_blocker_ports",
] as const;
export type SettingsBlocker = (typeof SETTINGS_BLOCKERS)[number];

export function evaluateServerFormState(input: {
  form: EditServerForm;
  systemService: boolean;
  isProgram: boolean;
  canEditImage: boolean;
  source: "software" | "image";
  changingSoftware: boolean;
  currentSoftware?: ServerSoftware;
  software: SoftwareChoice;
  jarFile: File | null;
  currentDisplayName: string;
  currentPolicy: AutostartPolicy;
  currentImage: string;
  currentMemoryGiB: string;
  currentStorageGiB: string;
  currentCpu: string;
  currentIdleStop: string;
  currentIdleAction: IdleAction;
  currentResume: boolean;
  currentCrashRestart: boolean;
  currentMaxCrash: string;
  currentNotify: ServerNotify;
  currentStartTimeout: string;
  tagsChanged: boolean;
  tagError: string | null;
  extraPortsChanged: boolean;
  extraPortsOk: boolean;
  startupChanges: Partial<ServerStartupSettings>;
  submitting: boolean;
  imageConfirmed: boolean;
  softwareConfirmed: boolean;
  eula: boolean;
}) {
  const displayName = input.form.displayName.trim();
  const cpu = input.form.cpu.trim();
  const cpuOk = cpu === input.currentCpu || cpuValid(cpu);
  const source = input.systemService || input.isProgram ? "image" : input.source;
  const pickingSoftware = source === "software" && (input.changingSoftware || !input.currentSoftware);
  const jarUpload = pickingSoftware && input.software.type === "custom" ? input.jarFile : null;
  const cur = choiceOf(input.currentSoftware);
  const softwareTouched =
    pickingSoftware &&
    input.software.type !== "" &&
    (input.software.type !== cur.type ||
      input.software.minecraftVersion !== cur.minecraftVersion ||
      input.software.build !== cur.build ||
      input.software.java !== cur.java ||
      input.software.jar.trim() !== cur.jar);
  const softwareIncomplete = softwareTouched && !softwareReady(input.software);
  const softwareChanged = softwareTouched && !softwareIncomplete;
  const softwareMoves =
    softwareChanged &&
    (!input.currentSoftware || input.software.type !== cur.type || input.software.minecraftVersion !== cur.minecraftVersion);
  const imageChanged = input.canEditImage && source === "image" && input.form.image !== input.currentImage;

  const memoryGiB = parseGiB(input.form.memory);
  const memoryOk = memoryGiB !== null && memoryGiB >= (input.isProgram ? MIN_PROGRAM_MEMORY_GIB : 1);
  const memoryChanged =
    memoryGiB === null ? input.form.memory.trim() !== input.currentMemoryGiB : memoryGiB !== parseGiB(input.currentMemoryGiB);
  const storageGiB = parseGiB(input.form.storage);
  const storageOk = storageGiB !== null && storageGiB >= 1 && isWholeGiB(storageGiB);
  const storageChanged =
    storageGiB === null
      ? input.form.storage.trim() !== input.currentStorageGiB
      : storageGiB !== parseGiB(input.currentStorageGiB);

  const maxCrash = countUpTo(input.form.maxCrash, MAX_CRASH_RESTARTS);
  const startTimeout = countUpTo(input.form.startTimeout, MAX_START_TIMEOUT_MINUTES);
  const startTimeoutChanged = !input.systemService && Number(input.form.startTimeout) !== Number(input.currentStartTimeout);
  const maxCrashChanged = input.form.crashRestart && Number(input.form.maxCrash) !== Number(input.currentMaxCrash);
  const notifyChanges = NOTIFY_KEYS.filter((k) => input.form.notify[k] !== input.currentNotify[k]);
  const recoveryChanged =
    !input.systemService &&
    (input.form.resume !== input.currentResume ||
      input.form.crashRestart !== input.currentCrashRestart ||
      maxCrashChanged ||
      notifyChanges.length > 0);

  const hasChanges =
    input.extraPortsChanged ||
    Object.keys(input.startupChanges).length > 0 ||
    recoveryChanged ||
    startTimeoutChanged ||
    input.tagsChanged ||
    input.tagError !== null ||
    displayName !== input.currentDisplayName ||
    input.form.autostartPolicy !== input.currentPolicy ||
    imageChanged ||
    softwareTouched ||
    !!jarUpload ||
    memoryChanged ||
    storageChanged ||
    cpu !== input.currentCpu ||
    input.form.idleStop !== input.currentIdleStop ||
    input.form.idleAction !== input.currentIdleAction;

  const blockers: Record<SettingsBlocker, boolean> = {
    edit_blocker_tags: input.tagError !== null,
    edit_server_software_incomplete: softwareIncomplete || (!!jarUpload && !softwareReady(input.software)),
    edit_blocker_software_confirm: softwareMoves && !input.softwareConfirmed,
    create_blocker_eula: softwareChanged && !input.currentSoftware && !input.eula,
    create_blocker_image: imageChanged && !imageReady(input.form.image),
    edit_blocker_image_confirm: imageChanged && !input.imageConfirmed,
    create_blocker_resources: !cpuOk || (memoryChanged && !memoryOk) || (storageChanged && !storageOk),
    edit_blocker_running: (maxCrashChanged && maxCrash === null) || (startTimeoutChanged && startTimeout === null),
    edit_blocker_ports: input.extraPortsChanged && !input.extraPortsOk,
  };
  const blocker = SETTINGS_BLOCKERS.find((key) => blockers[key]) ?? null;
  const restarts = restartLabels({
    software: softwareChanged || !!jarUpload,
    image: imageChanged,
    memory: memoryChanged,
    cpu: cpu !== input.currentCpu,
    idleAction: input.form.idleAction !== input.currentIdleAction,
    startupChanges: input.startupChanges,
  });

  return {
    displayName,
    cpu,
    cpuOk,
    pickingSoftware,
    jarUpload,
    softwareIncomplete,
    softwareChanged,
    softwareMoves,
    imageChanged,
    memoryGiB,
    memoryOk,
    memoryChanged,
    storageGiB,
    storageOk,
    storageChanged,
    maxCrash,
    maxCrashChanged,
    startTimeout,
    startTimeoutChanged,
    notifyChanges,
    hasChanges,
    restarts,
    blocker,
    canSubmit: hasChanges && blocker === null && !input.submitting,
  };
}

export function buildServerPatchPayload(input: {
  form: EditServerForm;
  systemService: boolean;
  displayName: string;
  currentDisplayName: string;
  currentPolicy: AutostartPolicy;
  imageChanged: boolean;
  imageConfirmed: boolean;
  softwareChanged: boolean;
  softwareMoves: boolean;
  currentSoftware?: ServerSoftware;
  software: SoftwareChoice;
  eula: boolean;
  memoryChanged: boolean;
  memoryGiB: number | null;
  storageChanged: boolean;
  storageGiB: number | null;
  cpu: string;
  currentCpu: string;
  currentIdleStop: string;
  currentIdleAction: IdleAction;
  currentResume: boolean;
  currentCrashRestart: boolean;
  maxCrashChanged: boolean;
  maxCrash: number | null;
  startTimeoutChanged: boolean;
  startTimeout: number | null;
  notifyChanges: readonly (typeof NOTIFY_KEYS)[number][];
  extraPortsChanged: boolean;
  extraPorts: ServerExtraPort[];
  startupChanges: Partial<ServerStartupSettings>;
  settingsBase: ServerSettingsBase;
}): Parameters<typeof api.patchServer>[1] {
  const payload: Parameters<typeof api.patchServer>[1] = { ...input.startupChanges };
  if (input.extraPortsChanged) payload.extraPorts = input.extraPorts;
  if (Object.keys(input.settingsBase).length > 0) payload.base = input.settingsBase;
  if (input.displayName !== input.currentDisplayName) payload.displayName = input.displayName;
  if (!input.systemService && input.form.autostartPolicy !== input.currentPolicy) {
    payload.autostartPolicy = input.form.autostartPolicy;
  }
  if (input.imageChanged) {
    payload.image = input.form.image;
    payload.confirmImageChange = input.imageConfirmed;
  }
  if (input.softwareChanged) {
    payload.software = softwareRequest(input.software);
    if (input.softwareMoves) payload.confirmSoftwareChange = true;
    if (!input.currentSoftware) payload.acceptEula = input.eula;
  }
  if (input.memoryChanged && input.memoryGiB !== null) {
    payload.memory = gibQuantity(input.memoryGiB);
  }
  if (input.storageChanged && input.storageGiB !== null) {
    payload.storage = gibQuantity(input.storageGiB);
  }
  if (input.cpu !== input.currentCpu) {
    payload.resources = { cpu: input.cpu };
  }
  if (input.startTimeoutChanged && input.startTimeout !== null) payload.startTimeoutSeconds = input.startTimeout * 60;
  if (!input.systemService) {
    if (input.form.idleStop !== input.currentIdleStop) payload.idleStopSeconds = Number(input.form.idleStop);
    if (input.form.idleAction !== input.currentIdleAction) payload.idleAction = input.form.idleAction;
    if (input.form.resume !== input.currentResume) payload.resumeAfterHostRestart = input.form.resume;
    if (input.form.crashRestart !== input.currentCrashRestart) payload.restartOnCrash = input.form.crashRestart;
    if (input.maxCrashChanged && input.maxCrash !== null) payload.maxCrashRestarts = input.maxCrash;
    if (input.notifyChanges.length > 0) {
      const notify: Partial<ServerNotify> = {};
      for (const k of input.notifyChanges) notify[k] = input.form.notify[k];
      payload.notify = notify;
    }
  }
  return payload;
}

export function resolveOwnerLabel(
  ownerName: string,
  fleetLoading: boolean,
  hasFleetData: boolean,
  ownerUnknown: boolean | undefined,
  hasOwnerRow: boolean,
  t: (key: string) => string,
): string {
  if (ownerName) return ownerName;
  if (fleetLoading && !hasFleetData) return "—";
  return t(hasOwnerRow && !ownerUnknown ? "ops:fleet_unclaimed" : "ops:fleet_owner_unknown");
}

export function applyCommaTagDraft(
  currentTags: string[],
  value: string,
): { nextTags?: string[]; nextDraft: string } {
  const parts = value.split(/[,，]/);
  if (parts.length === 1) return { nextDraft: value };
  const finished = parts.slice(0, -1).map((part) => part.trim()).filter((part) => part !== "");
  const merged = mergeTags(currentTags, finished);
  if (finished.some((part) => tagIssue(part) !== null) || merged.length > MAX_SERVER_TAGS) {
    return { nextDraft: value.replace(/[,，]/g, " ") };
  }
  return { nextTags: merged, nextDraft: parts[parts.length - 1] };
}
