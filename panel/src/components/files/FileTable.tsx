import { useEffect, useRef } from "react";
import { Download, FileArchive, FileText, Folder, Loader2, Pencil, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { isArchive } from "@/components/files/encoding";
import { FileMenu } from "@/components/files/FileMenu";
import { canCopy, isManaged, joinPath, parentOf, SECRET_CONFIG_PATH } from "@/components/files/names";
import { EmptyState } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { formatBytes, formatRelative } from "@/lib/format";
import type { ActionMessage } from "@/lib/hooks";
import type { ServerFileEntry } from "@/lib/types";
import { cn } from "@/lib/utils";
import { downloadTooltipTitle, renameTooltipTitle, type Naming } from "./serverFiles.utils";

export function FileTable({
  dir,
  readOnly,
  entries,
  truncated,
  searchActive,
  now,
  locale,
  selected,
  onSelect,
  checked,
  onCheckedChange,
  onSelectAll,
  menuPath,
  onMenuPathChange,
  opening,
  listLoading,
  listTarget,
  changing,
  waitTitle,
  downloading,
  unzipping,
  onLoadDir,
  onOpenFile,
  onStartUnzip,
  onDownload,
  onAskNaming,
  onRequestDelete,
  onCopyPaths,
  onSetMsg,
}: {
  dir: string;
  readOnly: boolean;
  entries: ServerFileEntry[] | null;
  truncated: boolean;
  searchActive: boolean;
  now: number;
  locale: string;
  selected: string | null;
  onSelect: (path: string | null) => void;
  checked: ReadonlySet<string>;
  onCheckedChange: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>;
  onSelectAll: (checked: boolean) => void;
  menuPath: string | null;
  onMenuPathChange: (path: string | null) => void;
  opening: string | null;
  listLoading: boolean;
  listTarget: string;
  changing: boolean;
  waitTitle: string;
  downloading: string | null;
  unzipping: string | null;
  onLoadDir: (path: string, cached?: boolean) => void;
  onOpenFile: (entry: ServerFileEntry) => void;
  onStartUnzip: (entry: ServerFileEntry) => void;
  onDownload: (entry: ServerFileEntry) => void;
  onAskNaming: (next: Naming) => void;
  onRequestDelete: (entry: ServerFileEntry) => void;
  onCopyPaths: (op: "copy" | "move", paths: string[]) => void;
  onSetMsg: (msg: ActionMessage | null) => void;
}) {
  const { t } = useTranslation("files");
  const longPress = useRef<ReturnType<typeof setTimeout> | null>(null);
  const longPressed = useRef(false);

  function cancelLongPress() {
    if (longPress.current !== null) clearTimeout(longPress.current);
    longPress.current = null;
  }

  useEffect(() => () => { if (longPress.current !== null) clearTimeout(longPress.current); }, []);

  if (entries && entries.length === 0) {
    return (
      <div className="p-4">
        <EmptyState title={t(searchActive ? "search_empty" : "empty_dir_title")} hint={searchActive ? undefined : t("empty_dir_hint")} />
      </div>
    );
  }

  return (
    <>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-xs">
          <thead>
            <tr className="border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
              <th className="w-9 px-3 py-2 font-normal">
                <Checkbox
                  aria-label={t("select_all")}
                  checked={!!entries?.length && entries.every((entry) => checked.has(joinPath(dir, entry.name)))}
                  onChange={(e) => onSelectAll(e.target.checked)}
                />
              </th>
              <th className="px-3.5 py-2 font-normal">{t("col_name")}</th>
              <th className="px-3.5 py-2 font-normal">{t("col_size")}</th>
              <th className="hidden px-3.5 py-2 font-normal sm:table-cell">{t("col_modified")}</th>
              <th className="w-px px-2 py-2 font-normal">
                <span className="sr-only">{t("col_actions")}</span>
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border/50">
            {(entries ?? []).map((e) => {
              const p = joinPath(dir, e.name);
              const managed = isManaged(p);
              const managedTitle = managed ? t("managed_no_rename") : undefined;
              const rename = () => onAskNaming({ kind: "rename", dir: parentOf(p), entry: { ...e, name: p.split("/").pop()! } });
              return (
                <tr
                  key={e.name}
                  onClick={() => {
                    if (longPressed.current) {
                      longPressed.current = false;
                      return;
                    }
                    onSelect(p);
                    if (e.is_dir) onLoadDir(p, true);
                    else onOpenFile(e);
                  }}
                  onContextMenu={(ev) => {
                    if (readOnly) return;
                    ev.preventDefault();
                    onMenuPathChange(p);
                  }}
                  onTouchStart={() => {
                    cancelLongPress();
                    if (readOnly) return;
                    longPressed.current = false;
                    longPress.current = setTimeout(() => {
                      longPressed.current = true;
                      onMenuPathChange(p);
                    }, 600);
                  }}
                  onTouchMove={cancelLongPress}
                  onTouchEnd={cancelLongPress}
                  onTouchCancel={cancelLongPress}
                  aria-selected={selected === p}
                  className={cn(
                    "cursor-pointer transition-colors hover:bg-accent/40",
                    selected === p && "bg-primary/10 ring-1 ring-inset ring-primary/30",
                  )}
                >
                  <td className="px-3 py-2" onClick={(ev) => ev.stopPropagation()}>
                    <Checkbox
                      aria-label={t("select_item", { name: e.name })}
                      checked={checked.has(p)}
                      onChange={(ev) => {
                        if (ev.target.checked && checked.size >= 500) {
                          onSetMsg({ kind: "error", text: t("selection_limit") });
                          return;
                        }
                        onCheckedChange((all) => {
                          const next = new Set(all);
                          if (ev.target.checked) next.add(p);
                          else next.delete(p);
                          return next;
                        });
                      }}
                    />
                  </td>
                  <td className="px-3.5 py-2">
                    {/* The name button lets keyboard/screen-reader focus reach each row; click bubbles to the row. */}
                    <button
                      type="button"
                      aria-label={t(e.is_dir ? "open_folder" : "open_file", { name: e.name })}
                      className={cn(
                        "flex min-w-0 max-w-full items-center gap-2 rounded text-left",
                        "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
                      )}
                    >
                      {e.is_dir ? (
                        <Folder className="h-3.5 w-3.5 shrink-0 text-primary" />
                      ) : (
                        <FileText className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      <span className="truncate font-mono text-xs text-foreground">{e.name}</span>
                      {(opening === p || (listLoading && listTarget === p)) && (
                        <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-muted-foreground" />
                      )}
                    </button>
                  </td>
                  <td className="whitespace-nowrap px-3.5 py-2 font-mono text-muted-foreground tabular-nums">
                    {e.is_dir ? "—" : formatBytes(e.size)}
                  </td>
                  <td className="hidden whitespace-nowrap px-3.5 py-2 text-xs text-muted-foreground sm:table-cell" title={e.mod_time}>
                    {e.mod_time ? formatRelative(e.mod_time, now, locale) : "—"}
                  </td>
                  <td className="px-2 py-1">
                    <div className="flex items-center justify-end gap-0.5" onClick={(ev) => ev.stopPropagation()}>
                      {!readOnly && !e.is_dir && isArchive(e.name) && (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          onClick={() => onStartUnzip(e)}
                          disabled={changing}
                          aria-label={t("unzip_item", { name: e.name })}
                          title={changing ? waitTitle : t("unzip_item", { name: e.name })}
                        >
                          {unzipping === p ? <Loader2 className="animate-spin" /> : <FileArchive />}
                        </Button>
                      )}
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        onClick={() => onDownload(e)}
                        disabled={p === SECRET_CONFIG_PATH || changing}
                        aria-label={t(e.is_dir ? "download_folder_item" : "download_item", { name: e.name })}
                        title={downloadTooltipTitle(t, p === SECRET_CONFIG_PATH, downloading === p, changing, waitTitle, e)}
                      >
                        {downloading === p ? <Loader2 className="animate-spin" /> : <Download />}
                      </Button>
                      {!readOnly && (
                        <>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            onClick={rename}
                            disabled={managed || changing}
                            aria-label={t("rename_item", { name: e.name })}
                            title={renameTooltipTitle(t, managed, changing, waitTitle, e.name)}
                          >
                            <Pencil />
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            className="hover:border-destructive/30 hover:bg-destructive/10 hover:text-destructive"
                            onClick={() => {
                              onSetMsg(null);
                              onRequestDelete(e);
                            }}
                            disabled={changing}
                            aria-label={t("delete_item", { name: e.name })}
                            title={changing ? waitTitle : t("delete_item", { name: e.name })}
                          >
                            <Trash2 />
                          </Button>
                          <FileMenu
                            name={e.name}
                            open={menuPath === p}
                            onOpenChange={(v) => onMenuPathChange(v ? p : null)}
                            actions={[
                              {
                                label: t("copy"),
                                disabled: changing || !canCopy(p),
                                title: canCopy(p) ? undefined : t("managed_no_copy"),
                                run: () => onCopyPaths("copy", [p]),
                              },
                              { label: t("cut"), disabled: changing || managed, title: managedTitle, run: () => onCopyPaths("move", [p]) },
                              { label: t("download_file"), disabled: changing || p === SECRET_CONFIG_PATH, run: () => onDownload(e) },
                              { label: t("rename"), disabled: changing || managed, title: managedTitle, run: rename },
                              { label: t("delete"), disabled: changing, run: () => onRequestDelete(e) },
                            ]}
                          />
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {truncated && (
        <p className="border-t border-border px-4 py-2 text-xs text-amber-500">
          {t(searchActive ? "search_truncated" : "list_truncated")}
        </p>
      )}
    </>
  );
}
