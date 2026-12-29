package software

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/safeopen"
	"github.com/BurntSushi/toml"
)

// Fetcher succeeds only when dest matches the requested digest.
type Fetcher interface {
	Fetch(ctx context.Context, f File, dest string) error
}

const RecordPath = ManagedDir + "/installed.json"

type Record struct {
	Format      int       `json:"format"`
	Plan        Plan      `json:"plan"`
	Launch      Launch    `json:"launch"`
	InstalledAt time.Time `json:"installedAt"`
}

type Installer struct {
	DataDir   string
	LevelName string
	Resolver  *Resolver
	Fetch     Fetcher
	// Proxy carries what the Forge and NeoForge installers download themselves; nil downloads directly.
	Proxy            *url.URL
	Java             string
	Log              io.Writer
	InstallerTimeout time.Duration
}

func (in *Installer) logf(format string, a ...any) {
	if in.Log != nil {
		fmt.Fprintf(in.Log, format+"\n", a...)
	}
}

func (in *Installer) abs(rel string) string {
	return filepath.Join(in.DataDir, filepath.FromSlash(rel))
}

const maxRecordBytes = 4 << 20

// ReadRecord returns (nil,nil) when no installation record exists; the server can change the record, so it is opened inside dataDir and read up to maxRecordBytes.
func ReadRecord(dataDir string) (*Record, error) {
	root, err := os.OpenRoot(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, _, err := safeopen.Regular(root, RecordPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rec Record
	if err := json.NewDecoder(io.LimitReader(f, maxRecordBytes)).Decode(&rec); err != nil {
		return nil, fmt.Errorf("software: parse %s: %w", RecordPath, err)
	}
	return &rec, nil
}

// Install reuses same-spec plans without metadata lookups, rechecking file digests and fetching only missing or changed content.
func (in *Installer) Install(ctx context.Context, s Spec) (*Launch, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	prev, err := ReadRecord(in.DataDir)
	if err != nil {
		in.logf("felis install-server: ignoring an unreadable installation record: %v", err)
		prev = nil
	}
	if s.Type == Custom {
		return in.installCustom(s, prev)
	}
	var plan *Plan
	reuse := prev != nil && prev.Format == PlanFormat && prev.Plan.Format == PlanFormat && prev.Plan.Spec.Key() == s.Key()
	if reuse {
		plan = &prev.Plan
		plan.addLog4jMitigation()
		in.logf("felis install-server: %s %s %s is installed; checking its files", s.Type, s.MinecraftVersion, s.Build)
	} else {
		in.logf("felis install-server: planning %s %s %s", s.Type, s.MinecraftVersion, s.Build)
		if plan, err = in.Resolver.Plan(ctx, s); err != nil {
			return nil, err
		}
	}

	for _, f := range plan.Files {
		if err := in.ensure(ctx, f); err != nil {
			return nil, err
		}
	}
	if plan.Paperclip && len(plan.Files) > 0 {
		in.prefetchPaperclip(ctx, plan.Files[0], s.MinecraftVersion)
	}

	launch := plan.Launch
	if plan.Installer != nil {
		var installed *Launch
		if reuse {
			installed = &prev.Launch
		}
		l, err := in.runForgeInstaller(ctx, plan, installed)
		if err != nil {
			return nil, err
		}
		launch = l
	}
	if err := in.placeMods(ctx, plan.Mods); err != nil {
		return nil, err
	}

	// A full volume has to fail here, before the world's folders move.
	rec := Record{Format: PlanFormat, Plan: *plan, Launch: launch, InstalledAt: time.Now().UTC()}
	if err := in.stageRecord(rec); err != nil {
		return nil, err
	}
	if !reuse {
		if err := in.arrangeDimensions(prev, s); err != nil {
			return nil, err
		}
	}
	if err := in.commitRecord(); err != nil {
		return nil, err
	}
	if prev != nil && !reuse {
		in.removeStale(prev.Plan, *plan)
	}
	return &launch, nil
}

func (in *Installer) installCustom(s Spec, prev *Record) (*Launch, error) {
	st, err := os.Stat(in.abs(s.Jar))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("software: the custom jar %s is not in the server's files yet; upload it, then start the server", s.Jar)
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("software: the custom jar %s is not a regular file", s.Jar)
	}
	in.removeProxyLite()
	launch := Launch{Jar: s.Jar, GameArgs: []string{"nogui"}}
	rec := Record{Format: PlanFormat, Plan: Plan{Format: PlanFormat, Spec: s, Launch: launch}, Launch: launch, InstalledAt: time.Now().UTC()}
	if err := in.stageRecord(rec); err != nil {
		return nil, err
	}
	if err := in.commitRecord(); err != nil {
		return nil, err
	}
	if prev != nil {
		in.removeStale(prev.Plan, rec.Plan)
	}
	return &launch, nil
}

// proxyLiteConfig is where an owner gives FabricProxy-Lite the forwarding secret by hand.
const proxyLiteConfig = "config/FabricProxy-Lite.toml"

// removeProxyLite removes the managed FabricProxy-Lite, which turns every player away without a secret; Fabric API stays for the other mods.
func (in *Installer) removeProxyLite() {
	var config struct {
		Secret string `toml:"secret"`
	}
	_, err := toml.DecodeFile(in.abs(proxyLiteConfig), &config)
	if config.Secret != "" || err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	jars, _ := filepath.Glob(in.abs(path.Join(ModsDir, ManagedPrefix+"*.jar")))
	for _, jar := range jars {
		if !slices.Contains(JarModIDs(jar), proxyLiteID) {
			continue
		}
		if err := os.Remove(jar); err != nil {
			in.logf("felis install-server: %s could not be removed: %v", filepath.Base(jar), err)
			continue
		}
		in.logf("felis install-server: removed %s, because a custom jar does not receive the forwarding secret", filepath.Base(jar))
	}
}

func (in *Installer) ensure(ctx context.Context, f File) error {
	if err := safeRel(f.Path); err != nil {
		return err
	}
	dest := in.abs(f.Path)
	ok, err := FileMatches(dest, f.Digest)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if f.Content != "" {
		return os.WriteFile(dest, []byte(f.Content), 0o644)
	}
	size := ""
	if f.Size >= 1<<20 {
		size = fmt.Sprintf(" (%d MB)", f.Size>>20)
	}
	in.logf("felis install-server: fetching %s%s", f.Path, size)
	if err := in.Fetch.Fetch(ctx, f, dest); err != nil {
		return fmt.Errorf("software: fetch %s: %w", f.Path, err)
	}
	return nil
}

func safeRel(p string) error {
	clean := path.Clean(p)
	if p == "" || strings.HasPrefix(p, "/") || clean == ".." || strings.HasPrefix(clean, "../") || clean != p {
		return fmt.Errorf("software: refusing path %q outside the server directory", p)
	}
	return nil
}

// closedMinecraftDownload is the shut-down address where Paper 1.12 builds look for the vanilla jar.
const closedMinecraftDownload = "https://s3.amazonaws.com/Minecraft.Download/"

func (in *Installer) prefetchPaperclip(ctx context.Context, jar File, mc string) {
	f, err := PaperclipDownload(in.abs(jar.Path))
	if err != nil {
		in.logf("felis install-server: not prefetching the vanilla jar: %v", err)
		return
	}
	if f == nil {
		return
	}
	if ok, err := FileMatches(in.abs(f.Path), f.Digest); err == nil && ok {
		return
	}
	if strings.HasPrefix(f.URL, closedMinecraftDownload) {
		game, err := in.Resolver.mojangServerFile(ctx, mc)
		if err != nil {
			in.logf("felis install-server: the vanilla jar could not be looked up: %v", err)
			return
		}
		f.URL = game.URL
	}
	if err := in.ensure(ctx, *f); err != nil {
		in.logf("felis install-server: the vanilla jar could not be prefetched (the server will download it): %v", err)
	}
}

// runForgeInstaller reuses a previous same-spec launch only while all referenced files remain present.
func (in *Installer) runForgeInstaller(ctx context.Context, plan *Plan, installed *Launch) (Launch, error) {
	inst := plan.Installer
	if err := in.ensure(ctx, inst.Jar); err != nil {
		return Launch{}, err
	}
	libs, serverJar, err := ForgeLibraries(in.abs(inst.Jar.Path), plan.Spec.MinecraftVersion)
	if installed != nil && in.launchPresent(*installed) && (installed.Jar != "" || argsNameVersion(installed.Args, inst.Version)) {
		if err != nil {
			in.logf("felis install-server: the libraries could not be checked: %v", err)
		}
		in.placeLibraries(ctx, libs)
		l := *installed
		l.JVMArgs = plan.Launch.JVMArgs
		return l, nil
	}
	if err != nil {
		return Launch{}, err
	}
	if plan.MojangServer != nil && serverJar != "" {
		mj := *plan.MojangServer
		mj.Path = serverJar
		if err := in.ensure(ctx, mj); err != nil {
			in.logf("felis install-server: the vanilla jar could not be placed ahead (the installer will download it): %v", err)
		}
	}
	in.placeLibraries(ctx, libs)
	timeout := in.InstallerTimeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	java := in.Java
	if java == "" {
		java = "java"
	}
	in.logf("felis install-server: running the %s installer %s", inst.Type, inst.Version)
	args := []string{"-jar", in.abs(inst.Jar.Path), "--installServer", in.DataDir}
	if in.Proxy != nil {
		args = append([]string{"-Dhttps.proxyHost=" + in.Proxy.Hostname(), "-Dhttps.proxyPort=" + in.Proxy.Port()}, args...)
	}
	cmd := exec.CommandContext(runCtx, java, args...)
	cmd.Dir = in.DataDir
	if in.Log != nil {
		cmd.Stdout, cmd.Stderr = in.Log, in.Log
	}
	if err := cmd.Run(); err != nil {
		return Launch{}, fmt.Errorf("software: the %s installer failed: %w", inst.Type, err)
	}
	l, err := ForgeLaunch(in.DataDir, *inst)
	if err != nil {
		return Launch{}, err
	}
	l.JVMArgs = plan.Launch.JVMArgs
	return l, nil
}

// placeLibraries fetches the loader's libraries that are missing or damaged; the installer or the server reports one that stays so.
func (in *Installer) placeLibraries(ctx context.Context, libs []File) {
	for _, f := range libs {
		if err := in.ensure(ctx, f); err != nil {
			in.logf("felis install-server: a library could not be put in place: %v", err)
		}
	}
}

func (in *Installer) launchPresent(l Launch) bool {
	var need []string
	if l.Jar != "" {
		need = append(need, l.Jar)
	}
	for _, a := range l.Args {
		if strings.HasPrefix(a, "@") {
			need = append(need, strings.TrimPrefix(a, "@"))
		} else if strings.HasSuffix(a, ".jar") {
			need = append(need, a)
		}
	}
	if len(need) == 0 {
		return false
	}
	for _, p := range need {
		if safeRel(p) != nil {
			return false
		}
		if _, err := os.Stat(in.abs(p)); err != nil {
			return false
		}
	}
	return true
}

// placeMods skips forwarding mods already supplied by owner jars with matching mod IDs and removes stale managed copies.
func (in *Installer) placeMods(ctx context.Context, mods []Mod) error {
	dir := in.abs(ModsDir)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ownIDs := map[string]bool{}
	want := map[string]bool{}
	for _, m := range mods {
		want[path.Base(m.Path)] = true
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jar") {
			continue
		}
		if strings.HasPrefix(name, ManagedPrefix) {
			if !want[name] {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		for _, id := range JarModIDs(filepath.Join(dir, name)) {
			ownIDs[id] = true
		}
	}
	for _, m := range mods {
		if ownIDs[m.ModID] {
			_ = os.Remove(in.abs(m.Path))
			in.logf("felis install-server: using the server's own %s", m.ModID)
			continue
		}
		if err := in.ensure(ctx, m.File); err != nil {
			return err
		}
	}
	return nil
}

// removeStale deletes only files named by the old managed plan, never unrelated worlds or config.
func (in *Installer) removeStale(old, cur Plan) {
	keep := map[string]bool{}
	for _, f := range cur.Files {
		keep[f.Path] = true
	}
	// A custom jar may load any library, and so may a loader whose installer does not list them.
	keepLibraries := cur.Spec.Type == Custom
	if cur.Installer != nil {
		keep[cur.Installer.Jar.Path] = true
		libs, _, err := ForgeLibraries(in.abs(cur.Installer.Jar.Path), cur.Spec.MinecraftVersion)
		keepLibraries = err != nil || len(libs) == 0
		for _, f := range libs {
			keep[f.Path] = true
		}
	}
	stale := append([]File{}, old.Files...)
	if old.Installer != nil {
		stale = append(stale, old.Installer.Jar)
	}
	for _, f := range stale {
		if keep[f.Path] || safeRel(f.Path) != nil {
			continue
		}
		if strings.HasPrefix(f.Path, ManagedDir+"/") || !keepLibraries && strings.HasPrefix(f.Path, LibrariesDir+"/") {
			_ = os.Remove(in.abs(f.Path))
		}
	}
}

const stagedRecordPath = RecordPath + ".tmp"

// stageRecord writes rec to disk without putting it in force; commitRecord does that.
func (in *Installer) stageRecord(rec Record) error {
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	p := in.abs(stagedRecordPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (in *Installer) commitRecord() error {
	return os.Rename(in.abs(stagedRecordPath), in.abs(RecordPath))
}
