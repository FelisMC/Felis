import type { QuotaInput } from "@/lib/types";

/** The caps as typed: whole servers, GB of memory and storage, CPU cores; an empty field is unlimited. */
export interface QuotaDraft {
  servers: string;
  memoryGB: string;
  cpuCores: string;
  storageGB: string;
}

type QuotaCaps = { [K in keyof QuotaInput]-?: number | null };

const MAX_CAP = 2 ** 31 - 1;

const showCap = (v: number | null | undefined, per = 1) => (v == null ? "" : String(v / per));

function parseCap(typed: string, scale = 1): number | null | undefined {
  const text = typed.trim();
  if (text === "") return null;
  if (!/^\d+(\.\d+)?$/.test(text)) return undefined;
  const cap = Math.round(Number(text) * scale);
  return cap <= MAX_CAP ? cap : undefined;
}

export function quotaDraft(caps: QuotaInput): QuotaDraft {
  return {
    servers: showCap(caps.max_servers),
    memoryGB: showCap(caps.max_memory_mb, 1024),
    cpuCores: showCap(caps.max_cpu_milli, 1000),
    storageGB: showCap(caps.max_storage_gb),
  };
}

/** quotaCaps reads a draft into the caps the server stores, or null when a field is invalid. */
export function quotaCaps(draft: QuotaDraft): QuotaCaps | null {
  const caps = {
    max_servers: /^\d*$/.test(draft.servers.trim()) ? parseCap(draft.servers) : undefined,
    max_memory_mb: parseCap(draft.memoryGB, 1024),
    max_cpu_milli: parseCap(draft.cpuCores, 1000),
    max_storage_gb: parseCap(draft.storageGB),
  };
  return Object.values(caps).includes(undefined) ? null : (caps as QuotaCaps);
}
