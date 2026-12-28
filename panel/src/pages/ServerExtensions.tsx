import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { FolderOpen, Info, Loader2, RefreshCw, Trash2, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { TabHeader } from "@/components/TabHeader";
import { EmptyState, ErrorState, Loading, NotYours, RefreshError } from "@/components/States";
import { FilesUnavailable } from "@/components/files/FilesUnavailable";
import { LiveWorldDialog } from "@/components/files/LiveWorldDialog";
import { UploadQueue } from "@/components/files/UploadQueue";
import { useFileOps } from "@/components/files/useFileOps";
import { useFileWorldConfirmation } from "@/components/files/useFileWorldConfirmation";
import { useUploads } from "@/components/files/useUploads";
import { holderText, useWorldJobs } from "@/components/files/useWorldJobs";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, errorCode, humanizeError } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import { STATUS_POLL_FAST_MS, useAsync, usePolling, useUnsavedGuard, type ActionMessage } from "@/lib/hooks";
import { loginOwnerOnly } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import type { ServerExtension } from "@/lib/types";
import { useServer } from "@/pages/ServerLayout";
import { ExtensionNotes } from "@/pages/extensions/ExtensionNotes";
import {
  duplicatedNames,
  type ExtensionFolder,
  extensionFolder,
  loaderNames,
  platformManaged,
  softwareNote,
} from "@/pages/extensions/extensions.utils";

export function ServerExtensions() {
  const { name, data: status, error: statusError, reload: reloadStatus, canManage } = useServer();
  const { t } = useTranslation("servers");
  const { isOwner } = useTier();
  const readOnly = loginOwnerOnly(name, isOwner);
  const live = status.phase === "Running" && status.desiredState === "Running";
  const accessible = status.phase === "Stopped" || live;
  const enabled = canManage && accessible;
  const world = useFileWorldConfirmation(name, canManage, live);
  const listing = useAsync(() => enabled ? api.listServerExtensions(name) : Promise.resolve(null), [name, enabled]);
  const { reload: reloadExtensions } = listing;
  const { reload: reloadWorlds } = world;
  const [message, setMessage] = useState<ActionMessage | null>(null);
  const [changing, setChanging] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<ServerExtension | null>(null);
  const [target, setTarget] = useState<ExtensionFolder>(extensionFolder(status.software) ?? "plugins");
  const input = useRef<HTMLInputElement>(null);
  const landed = useRef(false);
  const fileOps = useFileOps(name, enabled, live, listing.reload);
  const jobs = useWorldJobs(name, enabled, listing.reload);
  const held = !enabled || statusError != null || changing !== null || fileOps.running || jobs.holder !== null;
  const uploads = useUploads(name, {
    onLanded: () => { landed.current = true; },
    onOp: fileOps.ignore,
    beforeUpload: (path) => world.requireConfirmation([path]),
    onHeld: () => { jobs.refresh(); fileOps.refresh(); },
    hold: held,
  });
  const busy = held || uploads.busy;
  useUnsavedGuard(uploads.busy, "upload");
  usePolling(reloadStatus, STATUS_POLL_FAST_MS);
  useEffect(() => {
    if (uploads.busy || !landed.current) return;
    landed.current = false;
    reloadExtensions();
    reloadWorlds();
  }, [uploads.busy, reloadExtensions, reloadWorlds]);

  function heldElsewhere(error: unknown) {
    if (errorCode(error) !== "maintenance_in_progress") return;
    jobs.refresh();
    fileOps.refresh();
  }

  function requireWritable(paths: string[]) {
    if (busy) throw new Error(t("extensions_wait"));
    world.requireConfirmation(paths);
  }

  const renamed = (entry: ServerExtension) => entry.enabled ? entry.path + ".disabled" : entry.path.slice(0, -".disabled".length);

  async function toggle(entry: ServerExtension) {
    const to = renamed(entry);
    setMessage(null);
    if (!world.guard([entry.path, to], () => void toggle(entry))) return;
    try {
      requireWritable([entry.path, to]);
      setChanging(entry.path);
      await api.renameServerFile(name, entry.path, to);
      setMessage({ kind: "success", text: t(entry.enabled ? "extensions_disabled_success" : "extensions_enabled_success", { filename: entry.filename }) });
      listing.reload();
    } catch (error) {
      listing.reload();
      heldElsewhere(error);
      const text = errorCode(error) === "file_exists"
        ? t("extensions_toggle_exists", { filename: entry.filename, other: to.slice(to.lastIndexOf("/") + 1) })
        : humanizeError(error);
      setMessage({ kind: "error", text });
    } finally {
      setChanging(null);
    }
  }

  async function remove() {
    if (!deleting) return;
    // The dialog carried the live-world warning when one was due.
    if (world.needsConfirmation([deleting.path])) world.setConfirmed(true);
    requireWritable([deleting.path]);
    setChanging(deleting.path);
    try {
      await api.deleteServerFile(name, deleting.path);
      setMessage({ kind: "success", text: t("extensions_deleted_success", { filename: deleting.filename }) });
      listing.reload();
    } catch (error) {
      listing.reload();
      heldElsewhere(error);
      throw error;
    } finally {
      setChanging(null);
    }
  }

  function pickFiles() {
    if (world.guard([target], () => input.current?.click())) input.current?.click();
  }

  function add(files: File[]) {
    if (files.length === 0) return;
    try {
      requireWritable(files.map((file) => `${target}/${file.name}`));
      if (files.some((file) => !/\.jar$/i.test(file.name))) throw new Error(t("extensions_jar_required"));
      uploads.add(files, "", null, files.map((file) => `${target}/${file.name}`));
      setMessage(null);
    } catch (error) {
      setMessage({ kind: "error", text: humanizeError(error) });
    }
  }

  const entries = listing.data?.entries ?? [];
  const duplicates = duplicatedNames(entries);
  const note = softwareNote(status.software);
  function renderBody() {
    if (!canManage) return <NotYours title={t("extensions_not_yours_title")} body={t("extensions_not_yours_body")} />;
    return (
      <div className="space-y-4">
        {readOnly && (
          <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
            <Info className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t("files:login_owner_only")}
          </p>
        )}
        {note && (
          <p role="note" className="flex items-start gap-2 text-xs text-muted-foreground">
            <Info className="mt-px h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t(note)}
          </p>
        )}
        {live && !readOnly && (
          <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
            <Info className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t("extensions_restart_hint")}
          </p>
        )}
        {message && <MessageLine kind={message.kind} message={message.text} />}
        {!accessible ? (
          <FilesUnavailable name={name} status={status} onChanged={reloadStatus} />
        ) : (
          <Card className="overflow-hidden">
            <CardContent className="p-0">
              <div className="flex flex-wrap items-center gap-2 border-b border-border/60 px-3.5 py-2.5">
                {!readOnly && (
                  <>
                    <Select value={target} onValueChange={(value) => setTarget(value as ExtensionFolder)} disabled={busy}>
                      <SelectTrigger aria-label={t("extensions_upload_target")} className="w-40"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="plugins">{t("extensions_plugins")}</SelectItem>
                        <SelectItem value="mods">{t("extensions_mods")}</SelectItem>
                      </SelectContent>
                    </Select>
                    <Button variant="outline" disabled={busy} onClick={pickFiles}>
                      <Upload className="h-3.5 w-3.5" />{t("extensions_upload")}
                    </Button>
                  </>
                )}
                <input
                  ref={input}
                  type="file"
                  accept=".jar"
                  multiple
                  hidden
                  onChange={(event) => { add(Array.from(event.target.files ?? [])); event.target.value = ""; }}
                />
                <Button
                  variant="outline"
                  size="icon"
                  className="ml-auto"
                  disabled={busy || listing.loading}
                  onClick={() => { listing.reload(); world.reload(); jobs.refresh(); fileOps.refresh(); }}
                  aria-label={t("extensions_refresh")}
                >
                  {listing.loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                </Button>
              </div>
              {jobs.holder && (
                <p role="status" className="border-b border-border px-4 py-3 text-sm text-muted-foreground">
                  {t(`files:${holderText(jobs.holder)}`)}
                </p>
              )}
              {!jobs.holder && fileOps.running && (
                <p role="status" className="border-b border-border px-4 py-3 text-sm text-muted-foreground">
                  {t("files:wait_for_op")}
                </p>
              )}
              <UploadQueue uploads={uploads} dir={target} />
              {renderListing()}
            </CardContent>
          </Card>
        )}
      </div>
    );
  }

  function renderListing() {
    if (listing.loading && !listing.data) return <Loading />;
    if (listing.error && !listing.data) return <ErrorState error={listing.error} onRetry={listing.reload} />;
    return (
      <>
        {listing.error != null && <div className="p-4"><RefreshError error={listing.error} /></div>}
        {entries.length === 0 ? (
          <div className="p-4">
            <EmptyState
              title={t("extensions_empty_title")}
              hint={status.software?.type === "vanilla" ? undefined : t("extensions_empty_hint")}
            />
          </div>
        ) : (
          <div className="divide-y divide-border/50">
            {entries.map((entry) => (
              <article key={entry.path} aria-label={entry.filename} className="grid gap-3 px-3.5 py-3 lg:grid-cols-[minmax(0,1fr)_auto]">
                <div className="min-w-0 space-y-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant="outline">{t(entry.kind === "plugin" ? "extensions_plugin" : "extensions_mod")}</Badge>
                    <Badge variant={entry.enabled ? "default" : "outline"}>
                      {t(entry.enabled ? "extensions_enabled" : "extensions_disabled")}
                    </Badge>
                    {platformManaged(entry, status.software) && <Badge variant="outline">{t("extensions_managed")}</Badge>}
                    <span className="break-all font-mono text-xs text-muted-foreground">{entry.filename}</span>
                    <span className="font-mono text-[11px] tabular-nums text-muted-foreground">{formatBytes(entry.size)}</span>
                  </div>
                  {entry.metadata_status === "unavailable" ? (
                    <p className="text-xs text-amber-700 dark:text-amber-300">{t("extensions_metadata_unavailable")}</p>
                  ) : (
                    <ul className="grid gap-2">
                      {entry.metadata.map((item, index) => (
                        <li key={`${item.id}:${index}`} className="min-w-0">
                          <p className="flex flex-wrap items-baseline gap-x-2">
                            <span className="break-all text-[13px] font-medium text-foreground">{item.name}</span>
                            {item.id !== item.name && <span className="break-all font-mono text-xs text-muted-foreground">{item.id}</span>}
                            <span className="break-all text-xs text-muted-foreground">
                              {t("extensions_version", { version: item.version || t("extensions_unknown") })}
                            </span>
                          </p>
                          <dl className="mt-1 flex flex-wrap gap-x-5 gap-y-0.5 text-xs text-muted-foreground">
                            <div className="flex min-w-0 gap-1">
                              <dt>{t("extensions_authors")}</dt>
                              <dd className="min-w-0 break-all">{[...new Set(item.authors)].join(", ") || t("extensions_unknown")}</dd>
                            </div>
                            <div className="flex min-w-0 gap-1">
                              <dt>{t("extensions_loaders")}</dt>
                              <dd className="min-w-0 break-all">{loaderNames(item.loaders) || t("extensions_unknown")}</dd>
                            </div>
                          </dl>
                        </li>
                      ))}
                    </ul>
                  )}
                  <ExtensionNotes entry={entry} software={status.software} duplicate={duplicates.get(entry.path)} />
                </div>
                <div className="flex flex-wrap items-start gap-1.5">
                  {entry.config_path && (
                    <Button asChild variant="outline" size="sm">
                      <Link to={`/servers/${name}/files?path=${encodeURIComponent(entry.config_path)}`}>
                        <FolderOpen />{t("extensions_config")}
                      </Link>
                    </Button>
                  )}
                  {!readOnly && !platformManaged(entry, status.software) && (
                    <>
                      <Button variant="outline" size="sm" disabled={busy} loading={changing === entry.path} onClick={() => void toggle(entry)}>
                        {t(entry.enabled ? "extensions_disable" : "extensions_enable")}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        className="hover:border-destructive/30 hover:bg-destructive/10 hover:text-destructive"
                        disabled={busy}
                        onClick={() => { setMessage(null); setDeleting(entry); }}
                        aria-label={t("extensions_delete_item", { filename: entry.filename })}
                      >
                        <Trash2 />
                      </Button>
                    </>
                  )}
                </div>
              </article>
            ))}
          </div>
        )}
        {listing.data?.truncated && (
          <p className="border-t border-border p-4 text-xs text-amber-700 dark:text-amber-300">{t("extensions_truncated")}</p>
        )}
      </>
    );
  }

  return <>
    <TabHeader description={t("servers:extensions_link_desc")} />
    {renderBody()}
    <ConfirmDialog open={deleting !== null} onOpenChange={(open) => { if (!open) setDeleting(null); }}
      title={t("extensions_delete_title", { filename: deleting?.filename ?? "" })}
      description={deleting && world.needsConfirmation([deleting.path]) ? `${t("extensions_delete_body")} ${t("files:live_world_ask_body")}` : t("extensions_delete_body")}
      confirmLabel={t("files:delete")} onConfirm={remove} confirmDisabled={busy} />
    <LiveWorldDialog world={world} />
  </>;
}
