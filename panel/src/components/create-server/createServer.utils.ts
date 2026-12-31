import { gibQuantity, isWholeGiB, parseGiB } from "@/components/gib.utils";
import { imageReady } from "@/components/image.utils";
import { EMPTY_SOFTWARE, softwareReady, softwareRequest, type SoftwareChoice } from "@/components/software.utils";
import { serverNameIssue, type ServerNameIssue } from "@/lib/naming";
import type {
  AutostartPolicy,
  CreateServerRequest,
  ExecutionNode,
  NodeFreeMemory,
  SelfCreateRequest,
  ServerQuota,
} from "@/lib/types";

const CPU_DEFAULT_MILLI = 1000;
const MEMORY_DEFAULT_GIB = 4;
const MEMORY_STEP_GIB = 0.5;
const MIN_GAME_HOST_BYTES = 3584 * 2 ** 20;
/** Matches maxWorldSeed in internal/api/handlers_user.go. */
export const WORLD_SEED_MAX = 64;

export const DEFAULT_SOFTWARE: SoftwareChoice = { ...EMPTY_SOFTWARE, type: "paper" };

export type OwnerChoice = "me" | "other" | "none";
export type ResourceIssue = "invalid" | "quota" | null;
type DialogDescKey =
  | "self_create_desc"
  | "create_server_desc"
  | "create_server_desc_software_only";

export interface CreateServerForm {
  /** Empty until the display name gives one or it is typed; the server then assigns it. */
  name: string;
  /** Empty means the same as the name. */
  subdomain: string;
  displayName: string;
  nodeName: string;
  image: string;
  memory: string;
  storage: string;
  /** Cores as typed; null until the person changes the suggested value. */
  cpu: string | null;
  autostartPolicy: AutostartPolicy;
  /** Empty leaves the seed to the game. */
  seed: string;
}

/** identityIssue checks a typed name or subdomain; an empty one is filled in by the server. */
export function identityIssue(value: string): ServerNameIssue | null {
  return value === "" ? null : serverNameIssue(value);
}

/** RefusedIdentity is the name or subdomain the server turned down, with its reason. */
export interface RefusedIdentity {
  field: "name" | "subdomain";
  value: string;
  message: string;
}

const REFUSED_FIELD: Readonly<Record<string, RefusedIdentity["field"]>> = {
  already_exists: "name",
  world_volume_exists: "name",
  bad_name: "name",
  subdomain_taken: "subdomain",
  bad_subdomain: "subdomain",
};

export function refusedField(code: string | undefined): RefusedIdentity["field"] | null {
  return REFUSED_FIELD[code ?? ""] ?? null;
}

export function defaultPolicy(self: boolean, teamMode: boolean): AutostartPolicy {
  if (self) return "ownerOnly";
  return teamMode ? "public" : "allowlist";
}

export function resolveDialogDescKey(hasSelf: boolean, canUseImages: boolean): DialogDescKey {
  if (hasSelf) return "self_create_desc";
  if (canUseImages) return "create_server_desc";
  return "create_server_desc_software_only";
}

export function formatLeftGiB(mb: number): string {
  return String(Math.max(0, Math.floor((mb / 1024) * 10) / 10));
}

export function resolveMemoryToneClass(memoryIssue: ResourceIssue, overFree: boolean): string {
  if (memoryIssue) return "text-destructive";
  if (overFree) return "text-amber-700 dark:text-amber-300";
  return "text-muted-foreground";
}

export function formatCores(milli: number): string {
  return String(milli / 1000);
}

/** parseCores reads cores with at most three decimals as millicores. */
function parseCores(text: string): number | null {
  const trimmed = text.trim();
  return /^\d+(\.\d{1,3})?$/.test(trimmed) ? Math.round(Number(trimmed) * 1000) : null;
}

export interface CpuLimitState {
  value: string;
  milli: number | null;
  /** The CPU left in the quota; null for an administrator, who may leave the limit empty. */
  leftMilli: number | null;
  issue: ResourceIssue;
}

/** computeCpuLimit is null for an account whose quota leaves CPU uncapped. */
function computeCpuLimit(input: string | null, quota: ServerQuota | undefined): CpuLimitState | null {
  if (!quota) return optionalCpuLimit(input ?? "");
  if (quota.limits?.max_cpu_milli == null) return null;
  const leftMilli = Math.max(0, quota.limits.max_cpu_milli - quota.usage.cpu_milli);
  const value = input ?? formatCores(Math.min(CPU_DEFAULT_MILLI, leftMilli));
  const milli = parseCores(value);
  let issue: ResourceIssue = null;
  if (milli !== null && (milli > leftMilli || leftMilli === 0)) {
    issue = "quota";
  } else if (!milli) {
    issue = "invalid";
  }
  return { value, milli, leftMilli, issue };
}

function optionalCpuLimit(value: string): CpuLimitState {
  const milli = parseCores(value);
  return { value, milli, leftMilli: null, issue: value.trim() === "" || milli ? null : "invalid" };
}

interface ComputedResourceState {
  cpu: CpuLimitState | null;
  limits: ServerQuota["limits"] | null;
  quotaUsage: ServerQuota["usage"] | undefined;
  memoryLeft: number;
  storageLeft: number;
  freeBytes: number | null;
  freeMB: number;
  memory: string;
  memoryGiB: number | null;
  storageGiB: number | null;
  memoryIssue: ResourceIssue;
  storageIssue: ResourceIssue;
  overFree: boolean;
  hostTooSmall: boolean;
}

export function computeResourceState({
  cpuInput,
  memoryInput,
  storageInput,
  memoryTouched,
  selfQuota,
  freeMemory,
  distributed,
  nodeName,
  workers,
  minMemoryGiB = 1,
}: {
  cpuInput: string | null;
  memoryInput: string;
  storageInput: string;
  memoryTouched: boolean;
  selfQuota?: ServerQuota;
  freeMemory?: NodeFreeMemory[];
  distributed: boolean;
  nodeName: string;
  workers: ExecutionNode[];
  minMemoryGiB?: number;
}): ComputedResourceState {
  const limits = selfQuota?.limits ?? null;
  const quotaUsage = selfQuota?.usage;
  const memoryLeft =
    limits?.max_memory_mb != null && quotaUsage ? limits.max_memory_mb - quotaUsage.memory_mb : Infinity;
  const storageLeft =
    limits?.max_storage_gb != null && quotaUsage ? limits.max_storage_gb * 1024 - quotaUsage.storage_mb : Infinity;
  const free = (freeMemory ?? []).filter(
    (n) => !distributed || (nodeName ? n.node === nodeName : workers.some((w) => w.name === n.node)),
  );
  const freeBytes = free.length === 0 ? null : Math.max(...free.map((n) => n.bytes));
  const freeMB = freeBytes === null ? Infinity : freeBytes / 2 ** 20;
  const roomGiB = Math.min(freeMB, memoryLeft, selfQuota?.suggestedMemoryMb ?? Infinity) / 1024;
  const defaultMemory = Math.max(
    1,
    Math.min(MEMORY_DEFAULT_GIB, Math.floor(roomGiB / MEMORY_STEP_GIB) * MEMORY_STEP_GIB),
  );
  const memory = memoryTouched ? memoryInput : String(defaultMemory);

  const memoryGiB = parseGiB(memory);
  const storageGiB = parseGiB(storageInput);
  let memoryIssue: ResourceIssue = null;
  if (memoryGiB === null || memoryGiB < minMemoryGiB) {
    memoryIssue = "invalid";
  } else if (memoryGiB * 1024 > memoryLeft) {
    memoryIssue = "quota";
  }
  let storageIssue: ResourceIssue = null;
  if (storageGiB === null || storageGiB < 1 || !isWholeGiB(storageGiB)) {
    storageIssue = "invalid";
  } else if (storageGiB * 1024 > storageLeft) {
    storageIssue = "quota";
  }
  const overFree = memoryIssue === null && memoryGiB !== null && memoryGiB * 1024 > freeMB;
  const hosts = freeMemory ?? [];
  const hostTooSmall =
    !distributed && hosts.length > 0 && hosts.every((n) => !!n.capacity && n.capacity < MIN_GAME_HOST_BYTES);

  return {
    cpu: computeCpuLimit(cpuInput, selfQuota),
    limits,
    quotaUsage,
    memoryLeft,
    storageLeft,
    freeBytes,
    freeMB,
    memory,
    memoryGiB,
    storageGiB,
    memoryIssue,
    storageIssue,
    overFree,
    hostTooSmall,
  };
}

export function createInitialForm(staff: boolean, teamMode: boolean): CreateServerForm {
  return {
    name: "",
    subdomain: "",
    displayName: "",
    nodeName: "",
    image: "",
    memory: String(MEMORY_DEFAULT_GIB),
    storage: "10",
    cpu: null,
    autostartPolicy: defaultPolicy(!staff, teamMode),
    seed: "",
  };
}

export function resolveOwnerId(
  showOwner: boolean,
  owner: OwnerChoice,
  selfUserId: string | undefined,
  otherUserId: string | undefined,
): string | undefined {
  if (!showOwner || owner === "none") return undefined;
  return owner === "me" ? selfUserId : otherUserId;
}

/** formatUsedGiB shows a usage in MB and its cap, when there is one, in GiB with at most one decimal. */
function formatUsedGiB(usedMB: number, limitMB: number | null | undefined): string {
  const gib = (mb: number) => String(Math.round((mb / 1024) * 10) / 10);
  return limitMB == null ? `${gib(usedMB)} GiB` : `${gib(usedMB)} / ${gib(limitMB)} GiB`;
}

export function formatSelfQuotaSummary(
  limits: NonNullable<ServerQuota["limits"]>,
  quotaUsage: ServerQuota["usage"],
): { servers: string | number; memory: string; storage: string; cpu?: string } {
  return {
    servers: limits.max_servers != null ? `${quotaUsage.servers} / ${limits.max_servers}` : quotaUsage.servers,
    memory: formatUsedGiB(quotaUsage.memory_mb, limits.max_memory_mb),
    storage: formatUsedGiB(quotaUsage.storage_mb, limits.max_storage_gb == null ? null : limits.max_storage_gb * 1024),
    ...(limits.max_cpu_milli != null && {
      cpu: `${formatCores(quotaUsage.cpu_milli)} / ${formatCores(limits.max_cpu_milli)}`,
    }),
  };
}

type CreateFormBlocker =
  | "create_blocker_host"
  | "create_blocker_name"
  | "create_blocker_identity"
  | "create_blocker_software"
  | "create_blocker_eula"
  | "create_blocker_image"
  | "create_blocker_node"
  | "create_blocker_owner"
  | "create_blocker_resources";

/** createFormBlocker names the first thing the form still needs, in the order the fields appear. */
export function createFormBlocker({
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
  ownerUserPresent,
  resources,
}: {
  form: CreateServerForm;
  software: SoftwareChoice;
  eula: boolean;
  useSoftware: boolean;
  image: string;
  staff: boolean;
  distributed: boolean;
  workers: ExecutionNode[];
  showOwner: boolean;
  owner: OwnerChoice;
  ownerUserPresent: boolean;
  resources: ComputedResourceState;
}): CreateFormBlocker | null {
  if (resources.hostTooSmall) return "create_blocker_host";
  if (!form.name && !form.displayName.trim()) return "create_blocker_name";
  if (identityIssue(form.name) || identityIssue(form.subdomain)) return "create_blocker_identity";
  if (useSoftware && !softwareReady(software)) return "create_blocker_software";
  if (!useSoftware && !imageReady(image)) return "create_blocker_image";
  if (showOwner && owner === "other" && !ownerUserPresent) return "create_blocker_owner";
  if (staff && distributed && !workers.some((n) => n.name === form.nodeName)) return "create_blocker_node";
  if (resources.memoryIssue || resources.storageIssue || resources.cpu?.issue) return "create_blocker_resources";
  if (useSoftware && !eula) return "create_blocker_eula";
  return null;
}

/** ownDisplayName is the typed display name, or undefined when it adds nothing to the server name. */
function ownDisplayName(form: CreateServerForm): string | undefined {
  const trimmed = form.displayName.trim();
  return trimmed && trimmed !== form.name ? trimmed : undefined;
}

function seedField(form: CreateServerForm): { seed?: string } {
  const seed = form.seed.trim();
  return seed ? { seed } : {};
}

export function buildMyServerPayload(
  form: CreateServerForm,
  software: SoftwareChoice,
  resources: ComputedResourceState,
  eula: boolean,
): SelfCreateRequest {
  return {
    name: form.name,
    subdomain: form.subdomain || form.name,
    displayName: ownDisplayName(form),
    software: softwareRequest(software),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    ...(resources.cpu && { cpu: `${resources.cpu.milli}m` }),
    autostartPolicy: form.autostartPolicy,
    acceptEula: eula,
    ...seedField(form),
  };
}

export function buildAdminServerPayload({
  form,
  distributed,
  useSoftware,
  software,
  image,
  eula,
  ownerId,
  resources,
}: {
  form: CreateServerForm;
  distributed: boolean;
  useSoftware: boolean;
  software: SoftwareChoice;
  image: string;
  eula: boolean;
  ownerId: string | undefined;
  resources: ComputedResourceState;
}): CreateServerRequest {
  return {
    name: form.name,
    subdomain: form.subdomain || form.name,
    displayName: ownDisplayName(form),
    ...(distributed ? { nodeName: form.nodeName } : {}),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    ...(resources.cpu?.milli ? { resources: { cpu: `${resources.cpu.milli}m` } } : {}),
    autostartPolicy: form.autostartPolicy,
    ...(useSoftware ? { software: softwareRequest(software), acceptEula: eula, ...seedField(form) } : { image }),
    ...(ownerId ? { ownerId } : {}),
  };
}
