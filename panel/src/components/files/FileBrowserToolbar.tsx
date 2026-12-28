import { useRef, type SubmitEvent } from "react";
import {
  ArrowUp,
  ChevronRight,
  CloudDownload,
  FilePlus,
  FolderPlus,
  FolderUp,
  Loader2,
  RefreshCw,
  Search,
  Upload,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { canCopy, isManaged, parentOf, SECRET_CONFIG_PATH } from "@/components/files/names";
import { holderText } from "@/components/files/useWorldJobs";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { pasteRefused, type FileTask, type Naming } from "./serverFiles.utils";

export function FileBrowserToolbar({
  dir,
  readOnly,
  segments,
  listLoading,
  listTarget,
  held,
  changing,
  waitTitle,
  query,
  onQueryChange,
  searching,
  searchActive,
  onSearch,
  onLoadDir,
  onAddFiles,
  clipboard,
  onBeginTask,
  checked,
  onCopyPaths,
  onDownloadSelected,
  onOpenZipDialog,
  onOpenBatchDelete,
  onAskNaming,
  onOpenUrlDialog,
  onRefresh,
}: {
  dir: string;
  readOnly: boolean;
  segments: string[];
  listLoading: boolean;
  listTarget: string;
  held: Parameters<typeof holderText>[0] | null;
  changing: boolean;
  waitTitle: string;
  query: string;
  onQueryChange: (q: string) => void;
  searching: boolean;
  searchActive: boolean;
  onSearch: (e: SubmitEvent) => void;
  onLoadDir: (path: string, cached?: boolean) => void;
  onAddFiles: (files: readonly File[]) => void;
  clipboard: { op: "copy" | "move"; paths: string[] } | null;
  onBeginTask: (request: FileTask) => void;
  checked: ReadonlySet<string>;
  onCopyPaths: (op: "copy" | "move", paths: string[]) => void;
  onDownloadSelected: () => void;
  onOpenZipDialog: () => void;
  onOpenBatchDelete: () => void;
  onAskNaming: (next: Naming) => void;
  onOpenUrlDialog: () => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation("files");
  const fileInputRef = useRef<HTMLInputElement>(null);
  const folderInputRef = useRef<HTMLInputElement>(null);
  const pasteBlocked = clipboard !== null && pasteRefused(clipboard.paths, dir);
  const copyBlocked = ![...checked].every(canCopy);
  const cutBlocked = [...checked].some(isManaged);

  return (
    <>
      <div className="flex flex-wrap items-center gap-2 border-b border-border/60 px-3.5 py-2.5">
        <Button size="sm" variant="outline" onClick={() => onLoadDir(parentOf(dir), true)} disabled={dir === "" || listLoading}>
          <ArrowUp className="h-3.5 w-3.5" />
          {t("up")}
        </Button>
        <nav className="flex min-w-0 flex-wrap items-center gap-1 text-xs">
          <button
            type="button"
            onClick={() => onLoadDir("", true)}
            className={cn(
              "rounded px-1.5 py-0.5 hover:bg-accent",
              dir === "" ? "font-medium text-foreground" : "text-muted-foreground",
            )}
          >
            {t("root")}
          </button>
          {segments.map((seg, i) => {
            const target = segments.slice(0, i + 1).join("/");
            const last = i === segments.length - 1;
            return (
              <span key={target} className="flex items-center gap-1">
                <ChevronRight className="h-3.5 w-3.5 text-muted-foreground/60" />
                <button
                  type="button"
                  onClick={() => onLoadDir(target, true)}
                  className={cn(
                    "rounded px-1.5 py-0.5 font-mono text-xs hover:bg-accent",
                    last ? "font-medium text-foreground" : "text-muted-foreground",
                  )}
                >
                  {seg}
                </button>
              </span>
            );
          })}
        </nav>
        <div className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-1.5">
          {!readOnly && (
            <>
              <Button
                size="sm"
                variant="outline"
                onClick={() => fileInputRef.current?.click()}
                aria-label={t("upload")}
                title={t("upload_hint")}
              >
                <Upload className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">{t("upload")}</span>
              </Button>
              <input
                ref={fileInputRef}
                type="file"
                multiple
                hidden
                onChange={(e) => {
                  onAddFiles(Array.from(e.target.files ?? []));
                  e.target.value = "";
                }}
              />
              <Button
                size="sm"
                variant="outline"
                onClick={() => folderInputRef.current?.click()}
                aria-label={t("upload_folder")}
                title={t("upload_folder")}
              >
                <FolderUp className="h-3.5 w-3.5" />
                <span className="hidden md:inline">{t("upload_folder")}</span>
              </Button>
              <input
                ref={folderInputRef}
                type="file"
                multiple
                hidden
                {...{ webkitdirectory: "", directory: "" }}
                onChange={(e) => {
                  onAddFiles(Array.from(e.target.files ?? []));
                  e.target.value = "";
                }}
              />
              <Button
                size="sm"
                variant="outline"
                disabled={changing}
                aria-label={t("from_url")}
                title={changing ? waitTitle : t("from_url")}
                onClick={onOpenUrlDialog}
              >
                <CloudDownload className="h-3.5 w-3.5" />
                <span className="hidden md:inline">{t("from_url")}</span>
              </Button>
              <span aria-hidden="true" className="mx-0.5 h-4 w-px bg-border" />
              <Button
                size="sm"
                variant="outline"
                onClick={() => onAskNaming({ kind: "file", dir })}
                disabled={changing}
                aria-label={t("new_file")}
                title={changing ? waitTitle : t("new_file")}
              >
                <FilePlus className="h-3.5 w-3.5" />
                <span className="hidden md:inline">{t("new_file")}</span>
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={() => onAskNaming({ kind: "folder", dir })}
                disabled={changing}
                aria-label={t("new_folder")}
                title={changing ? waitTitle : t("new_folder")}
              >
                <FolderPlus className="h-3.5 w-3.5" />
                <span className="hidden md:inline">{t("new_folder")}</span>
              </Button>
              <span aria-hidden="true" className="mx-0.5 h-4 w-px bg-border" />
            </>
          )}
          <Button
            size="sm"
            variant="outline"
            className="px-2"
            onClick={onRefresh}
            disabled={listLoading}
            aria-label={t("refresh")}
            title={t("refresh")}
          >
            <RefreshCw className={cn("h-3.5 w-3.5", listLoading && "animate-spin")} />
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 border-b border-border/60 px-3.5 py-2">
        <form className="flex min-w-0 flex-1 gap-2" onSubmit={onSearch}>
          <Input
            aria-label={t("search_label")}
            placeholder={t("search_label")}
            value={query}
            maxLength={256}
            onChange={(e) => onQueryChange(e.target.value)}
            className="h-8 min-w-24"
          />
          <Button
            size="sm"
            variant="outline"
            className="h-8"
            disabled={!query.trim() || searching || listLoading}
            type="submit"
          >
            {searching ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
            {t("search")}
          </Button>
        </form>
        {searchActive && (
          <Button size="sm" variant="outline" onClick={() => onLoadDir(dir)}>
            {t("clear_search")}
          </Button>
        )}
        {!readOnly && clipboard && (
          <Button
            size="sm"
            variant="outline"
            disabled={changing || listLoading || pasteBlocked}
            onClick={() => onBeginTask({ kind: "transfer", op: clipboard.op, paths: clipboard.paths, to: dir })}
          >
            {t("paste_count", { count: clipboard.paths.length })}
          </Button>
        )}
        {!readOnly && pasteBlocked && <p className="w-full text-xs text-muted-foreground">{t("paste_same_folder")}</p>}
      </div>

      {checked.size > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 border-b border-border/60 bg-primary/5 px-3.5 py-2">
          <span className="mr-auto text-xs font-medium">{t("selected_count", { count: checked.size })}</span>
          {!readOnly && (
            <>
              <span title={copyBlocked ? t("managed_no_copy") : undefined}>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={changing || copyBlocked}
                  onClick={() => onCopyPaths("copy", [...checked])}
                >
                  {t("copy")}
                </Button>
              </span>
              <span title={cutBlocked ? t("managed_no_rename") : undefined}>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={changing || cutBlocked}
                  onClick={() => onCopyPaths("move", [...checked])}
                >
                  {t("cut")}
                </Button>
              </span>
            </>
          )}
          <Button
            size="sm"
            variant="outline"
            disabled={changing || checked.has(SECRET_CONFIG_PATH)}
            onClick={onDownloadSelected}
          >
            {t("download_selected")}
          </Button>
          {!readOnly && (
            <>
              <Button
                size="sm"
                variant="outline"
                disabled={changing || checked.has(SECRET_CONFIG_PATH)}
                onClick={onOpenZipDialog}
              >
                {t("zip_selected")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={changing}
                onClick={onOpenBatchDelete}
                className="text-destructive hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
              >
                {t("delete_selected")}
              </Button>
            </>
          )}
        </div>
      )}

      {listLoading && (
        <div role="status" className="flex items-center gap-2 border-b border-border bg-primary/5 px-4 py-2 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin text-primary" />
          {t("loading_folder", { path: listTarget || t("root") })}
        </div>
      )}

      {held !== null && (
        <section role="status" className="border-b border-border bg-muted/20 px-4 py-2.5">
          <p className="flex items-start gap-2.5 text-sm">
            <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin text-primary" />
            <span>{t(holderText(held))}</span>
          </p>
        </section>
      )}
    </>
  );
}
