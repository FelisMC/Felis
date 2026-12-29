package fileedit

import (
	"context"
	"io/fs"
	"os"
	"path"

	"felis.lolicon.best/internal/safeopen"
	"felis.lolicon.best/internal/software"
)

// modJars are the mods of a server and the loaders that define tags of their own.
var modJars = []string{
	"mods/*.jar",
	"libraries/net/neoforged/neoforge/*/*.jar",
	"libraries/net/minecraftforge/forge/*/*.jar",
}

// ModTags lists the tags and registry entries that the mods of a server define, by folder.
func (e *Editor) ModTags(ctx context.Context, server string) (map[string][]string, error) {
	res, err := e.run(ctx, server, JobParams{Op: OpModTags})
	return res.ModTags, err
}

func modTags(r *os.Root) Result {
	guard := NewGuard(r)
	var tags software.ModTags
	for _, pattern := range modJars {
		names, _ := fs.Glob(r.FS(), pattern) // only a malformed pattern is an error
		for _, name := range names[:min(len(names), MaxEntries)] {
			addModTags(r, guard, name, &tags)
		}
	}
	return Result{ModTags: tags.Sorted()}
}

// addModTags passes over a jar it cannot read, which the game reports at its start.
func addModTags(r *os.Root, guard Guard, name string, tags *software.ModTags) {
	seen, err := r.Lstat(name)
	if err != nil {
		return
	}
	info, ok := matchExtensionCandidate(r, guard, fs.FileInfoToDirEntry(seen))
	if !ok {
		return
	}
	f, err := safeopen.Same(r, path.Clean(name), info)
	if err != nil {
		return
	}
	defer f.Close()
	_ = tags.AddJar(f, info.Size())
}
