import { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import i18next from "i18next";
import { joinPath, parentOf, sortEntries } from "@/components/files/names";
import { api, errorCode, humanizeError } from "@/lib/api";
import type { ActionMessage } from "@/lib/hooks";
import type { ServerFileEntry } from "@/lib/types";

interface Search {
  dir: string;
  query: string;
}

/** The folder shown last on each server, opened again when the address names none. */
const lastFolders = new Map<string, string>();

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
  owned,
  accessible,
  setChecked,
  setMenuPath,
  setMsg,
}: {
  name: string;
  owned: boolean;
  accessible: boolean;
  setChecked: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>;
  setMenuPath: (path: string | null) => void;
  setMsg: (msg: ActionMessage | null) => void;
}) {
  const [params, setParams] = useSearchParams();
  const param = params.get("path");
  const address = param ?? "";
  const [dir, setDir] = useState(param ?? lastFolders.get(name) ?? "");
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
  const shown = useRef("");
  const wanted = useRef(dir);
  const searchShown = useRef<Search | null>(null);
  const searchWanted = useRef<Search | null>(null);
  // The folder in the address, including one the router has not applied yet.
  const written = useRef(address);
  function writeAddress(p: string, replace: boolean) {
    written.current = p;
    setParams((current) => {
      const next = new URLSearchParams(current);
      if (p === "") next.delete("path");
      else next.set("path", p);
      return next;
    }, { replace });
  }
  const latestWrite = useRef(writeAddress);
  latestWrite.current = writeAddress;
  const load = useCallback(
    async (p: string, cached = false) => {
      const ticket = ++loadSeq.current;
      wanted.current = p;
      searchShown.current = null;
      searchWanted.current = null;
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
        // Reading the folder on screen again keeps the selected entries that still exist.
        const keep = new Set(shown.current === `${name}:${at}` ? (r.entries ?? []).map((e) => joinPath(at, e.name)) : []);
        setChecked((all) => new Set([...all].filter((path) => keep.has(path))));
        shown.current = `${name}:${at}`;
        wanted.current = at;
        lastFolders.set(name, at);
        if (at !== written.current) latestWrite.current(at, true);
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

  const runSearch = useCallback(
    async (search: Search, repeated: boolean) => {
      const ticket = ++loadSeq.current;
      searchWanted.current = search;
      setSearching(true);
      try {
        const result = await api.searchServerFiles(name, search.dir, search.query);
        if (ticket !== loadSeq.current) return;
        searchShown.current = search;
        setEntries(sortEntries(result.entries));
        setTruncated(result.truncated);
        setSearchActive(true);
        const keep = new Set(repeated ? result.entries.map((e) => joinPath(search.dir, e.name)) : []);
        setChecked((all) => new Set([...all].filter((path) => keep.has(path))));
      } catch (e) {
        if (ticket !== loadSeq.current) return;
        searchWanted.current = searchShown.current;
        setMsg({ kind: "error", text: humanizeError(e) });
      } finally {
        if (ticket === loadSeq.current) setSearching(false);
      }
    },
    [name, setChecked, setMsg],
  );

  /** refresh reads the folder being opened or shown again after a background change, or repeats the search that replaced it. */
  const refresh = useCallback(() => {
    clearFolderCache();
    if (searchWanted.current) void runSearch(searchWanted.current, true);
    else void load(wanted.current);
  }, [clearFolderCache, load, runSearch]);

  useEffect(() => () => { ++loadSeq.current; }, []);
  useEffect(() => {
    if (owned && accessible) void load(wanted.current);
  }, [owned, accessible, load]);
  // The back and forward buttons change the address without a click on a folder.
  useEffect(() => {
    if (address === written.current) return;
    written.current = address;
    wanted.current = address;
    if (owned && accessible) void load(address, true);
  }, [address, owned, accessible, load]);
  useEffect(() => {
    if (!accessible) clearFolderCache();
  }, [accessible, clearFolderCache]);

  /** openFolder shows a folder the user chose and adds it to the browser history. */
  function openFolder(p: string, cached = false) {
    if (p !== written.current) writeAddress(p, false);
    void load(p, cached);
  }

  async function searchFiles() {
    if (!query.trim() || searching) return;
    setMsg(null);
    await runSearch({ dir, query: query.trim() }, false);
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
    openFolder,
    refresh,
    searchFiles,
    clearFolderCache,
  };
}
