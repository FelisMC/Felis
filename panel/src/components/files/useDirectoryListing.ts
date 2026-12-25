import { useCallback, useEffect, useRef, useState } from "react";
import i18next from "i18next";
import { parentOf, sortEntries } from "@/components/files/names";
import { api, errorCode, humanizeError } from "@/lib/api";
import type { ActionMessage } from "@/lib/hooks";
import type { ServerFileEntry } from "@/lib/types";

/** listNearest lists path, or its nearest parent that exists. */
async function listNearest(server: string, path: string) {
  for (let at = path; ; at = parentOf(at)) {
    try {
      return { at, listing: await api.listServerFiles(server, at) };
    } catch (e) {
      if (at === "" || errorCode(e) !== "not_found") throw e;
    }
  }
}

export function useDirectoryListing({
  name,
  initialDir,
  owned,
  accessible,
  setChecked,
  setMenuPath,
  setMsg,
}: {
  name: string;
  initialDir: string;
  owned: boolean;
  accessible: boolean;
  setChecked: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>;
  setMenuPath: (path: string | null) => void;
  setMsg: (msg: ActionMessage | null) => void;
}) {
  const [dir, setDir] = useState(initialDir);
  const [entries, setEntries] = useState<ServerFileEntry[] | null>(null);
  const [truncated, setTruncated] = useState(false);
  const [listErr, setListErr] = useState<unknown>(null);
  const [listLoading, setListLoading] = useState(false);
  const [listTarget, setListTarget] = useState("");
  const folders = useRef(new Map<string, { at: number; listing: Awaited<ReturnType<typeof api.listServerFiles>> }>());
  const [free, setFree] = useState<number | null>(null);
  const [query, setQuery] = useState("");
  const [searching, setSearching] = useState(false);
  const [searchActive, setSearchActive] = useState(false);

  // Only the newest load lands so slow answers cannot overwrite a later folder click.
  const loadSeq = useRef(0);
  const load = useCallback(
    async (p: string, cached = false) => {
      const ticket = ++loadSeq.current;
      setSearching(false);
      if (!cached) folders.current.clear();
      const previous = folders.current.get(`${name}:${p}`);
      setListLoading(true);
      setListTarget(p);
      setListErr(null);
      try {
        const fresh = cached && previous && Date.now() - previous.at < 30_000;
        const { at, listing: r } = fresh ? { at: p, listing: previous.listing } : await listNearest(name, p);
        if (ticket !== loadSeq.current) return;
        if (folders.current.size >= 20) folders.current.delete(folders.current.keys().next().value!);
        folders.current.set(`${name}:${at}`, { at: fresh ? previous.at : Date.now(), listing: r });
        setEntries(sortEntries(r.entries ?? []));
        setTruncated(r.truncated === true);
        setFree(r.free_bytes ?? null);
        setDir(at);
        setSearchActive(false);
        setChecked(new Set());
        setMenuPath(null);
        if (at !== p) setMsg({ kind: "error", text: i18next.t("files:folder_gone", { path: p }) });
      } catch (e) {
        if (ticket !== loadSeq.current) return;
        setEntries(null);
        setListErr(e);
      } finally {
        if (ticket === loadSeq.current) setListLoading(false);
      }
    },
    [name, setChecked, setMenuPath, setMsg],
  );

  const clearFolderCache = useCallback(() => {
    folders.current.clear();
  }, []);

  useEffect(() => () => { ++loadSeq.current; }, []);
  useEffect(() => {
    if (owned && accessible) void load(dir);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- Exclude dir because load updates it and would duplicate fetches.
  }, [owned, accessible, load]);
  useEffect(() => {
    if (!accessible) clearFolderCache();
  }, [accessible, clearFolderCache]);

  async function searchFiles() {
    if (!query.trim() || searching) return;
    const ticket = ++loadSeq.current;
    setSearching(true);
    setMsg(null);
    try {
      const result = await api.searchServerFiles(name, dir, query.trim());
      if (ticket !== loadSeq.current) return;
      setEntries(sortEntries(result.entries));
      setTruncated(result.truncated);
      setSearchActive(true);
      setChecked(new Set());
    } catch (e) {
      if (ticket === loadSeq.current) setMsg({ kind: "error", text: humanizeError(e) });
    } finally {
      if (ticket === loadSeq.current) setSearching(false);
    }
  }

  return {
    dir,
    entries,
    truncated,
    listErr,
    listLoading,
    listTarget,
    free,
    query,
    setQuery,
    searching,
    searchActive,
    load,
    searchFiles,
    clearFolderCache,
  };
}
