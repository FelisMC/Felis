package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"
)

func offsiteFetchUploads(fs *flag.FlagSet, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml (the host copy)")
	envFile := fs.String("env-file", defaultOffsiteEnvFile, "file with the [offsite] secrets, for variables not already set")
	uploadsDir := fs.String("uploads-dir", "", "host directory of the submission uploads volume (default: resolved from the uploads PVC, binding it if needed)")
	uploadsPVC := fs.String("uploads-pvc", platform.UploadsPVCName, "the submission uploads PVC, in the control-plane namespace")
	at := fs.String("at", "", "uploads index `version` to restore (default: the newest; List bucket contents on the off-site copy card shows them)")
	bundle := fs.String("bundle", "", "restore the uploads that belong to this database bundle `name`, instead of one index version")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	taken, err := bundleTime(*at, *bundle)
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-uploads: %v\n", err)
		return 2
	}
	cfg, env, err := loadOffsite(*cfgPath, *envFile)
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-uploads: %v\n", err)
		return 1
	}
	ctx, cancel := signalTimeout(6 * time.Hour)
	defer cancel()
	stamp, idx, lost, err := chooseIndex(ctx, env, offsite.UploadIndexes, *at, taken)
	if errors.Is(err, offsite.ErrNoUploadIndex) && *at == "" {
		fmt.Fprintln(stdout, "felis offsite fetch-uploads: the bucket holds no uploads, so there is nothing to put back")
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-uploads: %v\n", err)
		return 1
	}
	dir := *uploadsDir
	if dir == "" {
		if !isLocalUploadsPath(cfg.Registry.UserUploadsContext) {
			fmt.Fprintf(stderr, "felis offsite fetch-uploads: [registry] user_uploads_context %q is not the uploads volume; pass -uploads-dir to restore into a directory anyway\n", cfg.Registry.UserUploadsContext)
			return 2
		}
		if dir, err = resolveVolumeDir(ctx, platform.ControlNamespace(), *uploadsPVC, uploadsVolume, true, stderr); err != nil {
			fmt.Fprintf(stderr, "felis offsite fetch-uploads: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "felis offsite fetch-uploads: restoring uploads index %s (%d submission contexts, %s) into %s\n",
		stamp, len(idx.Contexts), offsite.HumanBytes(idx.Bytes()), dir)
	res, err := offsite.FetchUploads(ctx, env.bucket, env.key, idx, dir, platform.ControlPlaneUID, platform.ControlPlaneUID, stderr)
	fmt.Fprintf(stdout, "felis offsite fetch-uploads: %d written (%s), %d already in place, %d failed\n",
		res.Written, offsite.HumanBytes(res.Bytes), res.Present, len(res.Failures)+len(res.Unreadable))
	res.Unreadable = append(lost, res.Unreadable...)
	return finishFetch("fetch-uploads", res.FetchProblems, err, stdout, stderr)
}
