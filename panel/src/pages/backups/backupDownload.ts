import type { TFunction } from "i18next";
import { api, humanizeError } from "@/lib/api";
import { awaitExport, saveDownload } from "@/lib/download";
import { jobFailureText } from "@/lib/jobFailure";
import type { ExportTicket } from "@/lib/types";

export class ExportFailed extends Error {
  constructor(readonly reason?: string) {
    super(reason ?? "export failed");
  }
}

/** Waits for the archive and hands it to the browser; false once `alive` ended first. */
export async function deliverExport(t: TFunction, ticket: ExportTicket, alive: () => boolean): Promise<boolean> {
  const status = await awaitExport(ticket.ticket, alive);
  if (status === null) return false;
  if (status.state === "failed") throw new ExportFailed(jobFailureText(status.message ?? "", t) ?? status.message);
  saveDownload(await api.exportDownloadURL(ticket.ticket), ticket.filename);
  return true;
}

export function exportErrorText(t: TFunction, e: unknown): string {
  if (!(e instanceof ExportFailed)) return humanizeError(e);
  return e.reason ? t("export_failed_because", { reason: e.reason }) : t("export_failed");
}
