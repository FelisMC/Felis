import type { TFunction } from "i18next";
import { formatBytes } from "./format";
import { measuredDisk } from "./resourceUsage";
import type { ServerDiskUsage } from "./types";

// The refusal texts of k8scluster_disk.go; older schedule records hold them without the usage.
const REFUSAL_KEYS: Readonly<Record<string, string>> = {
  "the server's world volume reached its disk quota; remove files and wait for a successful usage sample before starting": "servers:disk_full_blocked",
  "the usage of the server's world volume could not be measured; reduce its number of files and wait for a successful usage sample before starting":
    "servers:disk_unmeasured_start",
};

const MEASURED = / \(last measured usage: (\d+) of (\d+) bytes\)$/;

function withUsage(text: string, usedBytes: number, limitBytes: number, t: TFunction): string {
  const usage = t("servers:disk_blocked_usage", { used: formatBytes(usedBytes), limit: formatBytes(limitBytes) });
  return `${text} ${usage}`;
}

/** diskBlockedText explains why the disk quota keeps a server from starting. */
export function diskBlockedText(disk: ServerDiskUsage | undefined, t: TFunction): string {
  const text = t(disk?.unmeasured ? "servers:disk_unmeasured_start" : "servers:disk_full_blocked");
  const measured = measuredDisk(disk);
  return measured ? withUsage(text, measured.usedBytes, measured.limitBytes, t) : text;
}

/** diskRefusalText translates the API's disk quota refusal and returns null for any other message. */
export function diskRefusalText(message: string, t: TFunction): string | null {
  const refusal = Object.keys(REFUSAL_KEYS).find((text) => message.startsWith(text));
  if (!refusal) return null;
  const text = t(REFUSAL_KEYS[refusal]);
  const measured = MEASURED.exec(message);
  return measured ? withUsage(text, Number(measured[1]), Number(measured[2]), t) : text;
}
