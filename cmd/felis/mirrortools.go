package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/imagepush"
	"felis.lolicon.best/internal/store"
)

// defaultBuildToolsStatus records mirror-build-tools' last run, from which the watchdog tells a stale vulnerability database.
const defaultBuildToolsStatus = "/var/lib/felis/build-tools/status.json"

// cmdMirrorBuildTools copies the build tools and Java runtimes into the registry with the platform credential.
func cmdMirrorBuildTools(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mirror-build-tools", flag.ContinueOnError)
	fs.SetOutput(stderr)
	endpoint := fs.String("endpoint", "127.0.0.1:5000", "host[:port] of the registry to write to (plain HTTP)")
	only := fs.String("only", "", "comma-separated tool names to copy (default: all of "+toolNames()+")")
	status := fs.String("status", defaultBuildToolsStatus, `file to record the run in ("" records nothing)`)
	secrets := fs.String("secrets-env", "/etc/felis/secrets.env", "installer secrets file holding REGISTRY_PLATFORM_TOKEN, read when FELIS_REGISTRY_PASSWORD is unset")
	platformFlag := fs.String("platform", "", "os/arch of the images to copy (default: this machine's)")
	cfgPath := fs.String("config", "", "optional path to felis.toml to read the custom_images feature state")
	includeBuildTools := fs.String("include-build-tools", "auto", "whether to mirror the build tools (BuildKit, Trivy and its databases): auto, true, or false")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	var cfg *config.Config
	if *cfgPath != "" {
		loaded, err := config.Load(*cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "felis mirror-build-tools: %v\n", err)
			return 2
		}
		cfg = loaded
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	withBuildTools, err := resolveIncludeBuildTools(ctx, *includeBuildTools, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "felis mirror-build-tools: %v\n", err)
		return 2
	}
	tools, err := selectTools(*only, withBuildTools)
	if err != nil {
		fmt.Fprintf(stderr, "felis mirror-build-tools: %v\n", err)
		return 2
	}
	user, pass, err := registryWriteCredential(*secrets)
	if err != nil {
		fmt.Fprintf(stderr, "felis mirror-build-tools: %v\n", err)
		return 2
	}
	p := &imagepush.Pusher{Scheme: "http", Username: user, Password: pass, Log: stdout}
	src := &imagepush.Source{Platform: *platformFlag}
	if mirror := os.Getenv("FELIS_DOCKER_MIRROR"); mirror != "" {
		src.HubMirror, err = url.Parse(mirror)
		if err != nil || src.HubMirror.Host == "" {
			fmt.Fprintf(stderr, "felis mirror-build-tools: FELIS_DOCKER_MIRROR %q is no address such as https://mirror.example.com\n", mirror)
			return 2
		}
	}
	started := time.Now()
	var failed []string
	for _, t := range tools {
		dst := strings.TrimSuffix(*endpoint, "/") + "/" + t.Mirror
		if _, err := p.Mirror(ctx, src, t.Source, dst); err != nil {
			fmt.Fprintf(stderr, "felis mirror-build-tools: %s: %v\n", t.Name, err)
			failed = append(failed, t.Name+": "+err.Error())
		}
	}
	if *status != "" {
		st, err := imagepush.ReadMirrorStatus(*status)
		if err != nil || st == nil {
			st = &imagepush.MirrorStatus{}
		}
		st.LastAttempt = started
		st.LastError = strings.Join(failed, "; ")
		if len(failed) == 0 {
			st.LastSuccess = started
		}
		if err := imagepush.WriteMirrorStatus(*status, *st); err != nil {
			fmt.Fprintf(stderr, "felis mirror-build-tools: record %s: %v\n", *status, err)
		}
	}
	if len(failed) > 0 {
		return 1
	}
	return 0
}

// effectiveCustomImages prefers the panel's choice, retrying an unanswered database for window; with an error it returns felis.toml's.
func effectiveCustomImages(ctx context.Context, cfg *config.Config, window time.Duration) (bool, error) {
	def := cfg.Features.DefaultCustomImages()
	if cfg.Database.URL == "" {
		return def, nil
	}
	ctx, cancel := context.WithTimeout(ctx, window+10*time.Second)
	defer cancel()
	drv, err := store.OpenRetrying(ctx, cfg.Database.URL, window, podDBInterval, nil)
	if err != nil {
		return def, err
	}
	defer drv.Close()
	stored, err := readStoredFeatures(ctx, drv.DB())
	if err != nil || stored == nil {
		return def, err
	}
	return stored.CustomImages, nil
}

func resolveIncludeBuildTools(ctx context.Context, mode string, cfg *config.Config) (bool, error) {
	switch strings.TrimSpace(mode) {
	case "", "auto":
		if cfg == nil {
			return true, nil
		}
		enabled, err := effectiveCustomImages(ctx, cfg, podDBWindow)
		if err != nil {
			return false, fmt.Errorf("read the custom image setting: %w", err)
		}
		return enabled, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid -include-build-tools %q (want auto, true, or false)", mode)
	}
}

func mirroredTools() []build.Tool {
	return append(append([]build.Tool{}, build.RuntimeImages...), build.Tools...)
}

func toolNames() string {
	var names []string
	for _, t := range mirroredTools() {
		names = append(names, t.Name)
	}
	return strings.Join(names, ",")
}

func selectTools(only string, includeBuildTools bool) ([]build.Tool, error) {
	if only == "" {
		if !includeBuildTools {
			return append([]build.Tool{}, build.RuntimeImages...), nil
		}
		return mirroredTools(), nil
	}
	var out []build.Tool
	for _, name := range strings.Split(only, ",") {
		name = strings.TrimSpace(name)
		found := false
		for _, t := range mirroredTools() {
			if t.Name == name {
				out = append(out, t)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown tool %q (known: %s)", name, toolNames())
		}
	}
	return out, nil
}
