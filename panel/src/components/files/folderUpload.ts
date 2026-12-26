interface FileEntry {
  name: string;
  isFile: boolean;
  isDirectory: boolean;
  file: (success: (file: File) => void, failure: (error: DOMException) => void) => void;
  createReader: () => { readEntries: (success: (entries: FileEntry[]) => void, failure: (error: DOMException) => void) => void };
}

export async function droppedFiles(data: DataTransfer): Promise<{ files: File[]; paths: string[] }> {
  // The browser empties the drop data at the first await.
  const dropped = Array.from(data.items ?? [])
    .filter((item) => item.kind === "file")
    .map((item) => ({ entry: (item.webkitGetAsEntry?.() ?? null) as FileEntry | null, file: item.getAsFile() }));
  const plain = data.items?.length ? [] : Array.from(data.files);
  const files: File[] = [];
  const paths: string[] = [];
  async function walk(entry: FileEntry, parent: string) {
    const path = parent ? `${parent}/${entry.name}` : entry.name;
    if (entry.isFile) {
      files.push(await new Promise<File>((resolve, reject) => entry.file(resolve, reject)));
      paths.push(path);
      return;
    }
    if (!entry.isDirectory) return;
    const reader = entry.createReader();
    for (;;) {
      const entries = await new Promise<FileEntry[]>((resolve, reject) => reader.readEntries(resolve, reject));
      if (entries.length === 0) break;
      for (const child of entries) await walk(child, path);
    }
  }
  for (const { entry, file } of dropped) {
    if (entry) await walk(entry, "");
    else if (file) plain.push(file);
  }
  files.push(...plain);
  paths.push(...plain.map((file) => file.name));
  return { files, paths };
}
