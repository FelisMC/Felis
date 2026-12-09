import { gibQuantity, isWholeGiB, parseGiB } from "@/components/GiBInput";
import { softwareReady, softwareRequest, type SoftwareChoice } from "@/components/SoftwarePicker";
import { serverNameIssue } from "@/lib/naming";
import type {
  AutostartPolicy,
  CreateServerRequest,
  ExecutionNode,
  NodeFreeMemory,
  SelfCreateRequest,
  ServerQuota,
} from "@/lib/types";

export const MEMORY_DEFAULT_GIB = 4;
export const MEMORY_STEP_GIB = 0.5;
export const MIN_GAME_HOST_BYTES = 3584 * 2 ** 20;

export type OwnerChoice = "me" | "other" | "none";
export type ResourceIssue = "invalid" | "quota" | null;
export type DialogDescKey =
  | "self_create_desc"
  | "create_server_desc"
  | "create_server_desc_software_only";

export interface CreateServerForm {
  name: string;
  subdomain: string;
  displayName: string;
  nodeName: string;
  image: string;
  memory: string;
  storage: string;
  autostartPolicy: AutostartPolicy;
}

export function policyOptions(
  t: (key: string) => string,
  teamMode: boolean,
): { value: AutostartPolicy; label: string }[] {
  return [
    { value: "ownerOnly", label: t(teamMode ? "create_server_policy_manual" : "create_server_policy_owner") },
    { value: "public", label: t("create_server_policy_public") },
    { value: "allowlist", label: t("create_server_policy_allowlist") },
  ];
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

export interface ComputedResourceState {
  limits: ServerQuota["limits"] | null;
  quotaUsage: ServerQuota["usage"] | undefined;
  memoryLeft: number;
  storageLeft: number;
  freeBytes: number | null;
  freeMB: number;
  defaultMemory: number;
  memory: string;
  memoryGiB: number | null;
  storageGiB: number | null;
  memoryIssue: ResourceIssue;
  storageIssue: ResourceIssue;
  overFree: boolean;
  hostTooSmall: boolean;
}

export function computeResourceState({
  memoryInput,
  storageInput,
  memoryTouched,
  selfQuota,
  freeMemory,
  distributed,
  nodeName,
  workers,
}: {
  memoryInput: string;
  storageInput: string;
  memoryTouched: boolean;
  selfQuota?: ServerQuota;
  freeMemory?: NodeFreeMemory[];
  distributed: boolean;
  nodeName: string;
  workers: ExecutionNode[];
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
  const roomGiB = Math.min(freeMB, memoryLeft) / 1024;
  const defaultMemory = Math.max(
    1,
    Math.min(MEMORY_DEFAULT_GIB, Math.floor(roomGiB / MEMORY_STEP_GIB) * MEMORY_STEP_GIB),
  );
  const memory = memoryTouched ? memoryInput : String(defaultMemory);

  const memoryGiB = parseGiB(memory);
  const storageGiB = parseGiB(storageInput);
  let memoryIssue: ResourceIssue = null;
  if (memoryGiB === null || memoryGiB < 1) {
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
    limits,
    quotaUsage,
    memoryLeft,
    storageLeft,
    freeBytes,
    freeMB,
    defaultMemory,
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
    autostartPolicy: defaultPolicy(!staff, teamMode),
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

export function formatSelfQuotaSummary(
  limits: NonNullable<ServerQuota["limits"]>,
  quotaUsage: ServerQuota["usage"],
): { servers: string | number; memory: string } {
  return {
    servers: limits.max_servers != null ? `${quotaUsage.servers} / ${limits.max_servers}` : quotaUsage.servers,
    memory:
      limits.max_memory_mb != null ? `${quotaUsage.memory_mb} / ${limits.max_memory_mb} MB` : `${quotaUsage.memory_mb} MB`,
  };
}

export type CreateFormBlocker =
  | "create_blocker_name"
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
  if (serverNameIssue(form.name) !== null || serverNameIssue(form.subdomain) !== null) return "create_blocker_name";
  if (useSoftware && !softwareReady(software)) return "create_blocker_software";
  if (!useSoftware && !image) return "create_blocker_image";
  if (showOwner && owner === "other" && !ownerUserPresent) return "create_blocker_owner";
  if (staff && distributed && !workers.some((n) => n.name === form.nodeName)) return "create_blocker_node";
  if (resources.memoryIssue !== null || resources.storageIssue !== null) return "create_blocker_resources";
  if (useSoftware && !eula) return "create_blocker_eula";
  return null;
}

export function buildMyServerPayload(
  form: CreateServerForm,
  software: SoftwareChoice,
  resources: ComputedResourceState,
  eula: boolean,
): SelfCreateRequest {
  const trimmed = form.displayName.trim();
  const displayName = trimmed && trimmed !== form.name ? trimmed : undefined;
  return {
    name: form.name,
    subdomain: form.subdomain,
    displayName,
    software: softwareRequest(software),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    autostartPolicy: form.autostartPolicy,
    acceptEula: eula,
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
  const trimmed = form.displayName.trim();
  const displayName = trimmed && trimmed !== form.name ? trimmed : undefined;
  return {
    name: form.name,
    subdomain: form.subdomain,
    displayName,
    ...(distributed ? { nodeName: form.nodeName } : {}),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    autostartPolicy: form.autostartPolicy,
    ...(useSoftware ? { software: softwareRequest(software), acceptEula: eula } : { image }),
    ...(ownerId ? { ownerId } : {}),
  };
}
