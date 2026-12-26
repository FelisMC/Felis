package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/imagepush"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/registrygate"
	"felis.lolicon.best/internal/registryprune"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// registryImages lists and restores with the platform credential and reads manifests and blobs anonymously.
type registryImages struct {
	host   string
	index  *registryprune.Client
	source *imagepush.Source
	pusher *imagepush.Pusher
}

func newRegistryImages(endpoint, user, pass string) *registryImages {
	return &registryImages{
		host:   endpoint,
		index:  &registryprune.Client{Endpoint: "http://" + endpoint, User: user, Token: pass},
		source: &imagepush.Source{Scheme: "http"},
	}
}

func (r *registryImages) Repositories(ctx context.Context) ([]string, error) {
	return r.index.Repositories(ctx)
}

func (r *registryImages) Revisions(ctx context.Context, repo string) ([]string, map[string]string, error) {
	idx, err := r.index.Index(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	digests := make([]string, 0, len(idx.Revisions))
	for _, rev := range idx.Revisions {
		digests = append(digests, rev.Digest)
	}
	return digests, idx.Tags, nil
}

func (r *registryImages) Manifest(ctx context.Context, repo, digest string) ([]byte, string, error) {
	body, mt, err := r.source.Manifest(ctx, r.host, repo, digest)
	return body, mt, registryGone(err)
}

func (r *registryImages) Blob(ctx context.Context, repo, digest string) (io.ReadCloser, error) {
	rc, err := r.source.Blob(ctx, r.host, repo, digest)
	return rc, registryGone(err)
}

func (r *registryImages) PutBlob(ctx context.Context, repo, digest string, size int64, open func() (io.ReadCloser, error)) error {
	return r.pusher.UploadBlob(ctx, r.host, repo, digest, size, open)
}

func (r *registryImages) PutManifest(ctx context.Context, repo, reference, mediaType string, body []byte) error {
	_, err := r.pusher.PutManifest(ctx, r.host, repo, reference, mediaType, body)
	return err
}

// Collect server-spec and whitelist digest pins needed when restoring registry images.
func imagePins(db *sql.DB, host, ns string) func(ctx context.Context) (map[string][]string, error) {
	return func(ctx context.Context) (map[string][]string, error) {
		cl, err := buildSystemServerClient()
		if err != nil {
			return nil, fmt.Errorf("reach the cluster: %w", err)
		}
		var servers v1alpha1.MinecraftServerList
		if err := cl.List(ctx, &servers, client.InNamespace(ns)); err != nil {
			return nil, fmt.Errorf("list MinecraftServers: %w", err)
		}
		refs := make([]string, 0, len(servers.Items))
		for _, s := range servers.Items {
			refs = append(refs, s.Spec.Image)
		}
		rows, err := db.QueryContext(ctx, `SELECT image_ref FROM image_whitelist`)
		if err != nil {
			return nil, fmt.Errorf("read the image whitelist: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var ref string
			if err := rows.Scan(&ref); err != nil {
				return nil, fmt.Errorf("read the image whitelist: %w", err)
			}
			refs = append(refs, ref)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read the image whitelist: %w", err)
		}
		pins := map[string][]string{}
		for _, ref := range refs {
			repo, _, digest, ok := registryprune.ParseRef(ref, host)
			if ok && digest != "" && !slices.Contains(pins[repo], digest) {
				pins[repo] = append(pins[repo], digest)
			}
		}
		return pins, nil
	}
}

// registryGone marks a 404 as a manifest or blob the registry does not hold.
func registryGone(err error) error {
	var se *imagepush.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return fmt.Errorf("%w: %w", offsite.ErrImageGone, err)
	}
	return err
}

// Use the flag or the in-cluster registry's Service; off disables registry copies.
func offsiteRegistryEndpoint(flag string, reg config.RegistryConfig) string {
	switch flag {
	case "off":
		return ""
	case "":
	default:
		return flag
	}
	host, _, _ := strings.Cut(reg.URL, "/")
	name, _, _ := strings.Cut(host, ":")
	if !strings.HasSuffix(name, ".svc") && !strings.HasSuffix(name, ".svc.cluster.local") {
		return ""
	}
	return host
}

// Explicit registry credentials override the installer's platform token.
func registryWriteCredential(secrets string) (string, string, error) {
	if err := loadEnvFile(secrets); err != nil {
		return "", "", fmt.Errorf("read %s: %w", secrets, err)
	}
	user, pass := os.Getenv("FELIS_REGISTRY_USERNAME"), os.Getenv("FELIS_REGISTRY_PASSWORD")
	if pass == "" {
		user, pass = registrygate.PrincipalPlatform, os.Getenv("REGISTRY_PLATFORM_TOKEN")
	}
	if pass == "" {
		return "", "", errors.New("no registry credential: set FELIS_REGISTRY_PASSWORD or run as root on the node (REGISTRY_PLATFORM_TOKEN in /etc/felis/secrets.env)")
	}
	return user, pass, nil
}

func offsiteFetchImages(fs *flag.FlagSet, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml (the host copy)")
	envFile := fs.String("env-file", defaultOffsiteEnvFile, "file with the [offsite] secrets, for variables not already set")
	registry := fs.String("registry", "", "host[:port] of the registry to push into (default: the in-cluster registry's Service)")
	secrets := fs.String("secrets-env", "/etc/felis/secrets.env", "installer secrets file holding REGISTRY_PLATFORM_TOKEN, read when FELIS_REGISTRY_PASSWORD is unset")
	at := fs.String("at", "", "registry index `version` to restore (default: the newest; List bucket contents on the off-site copy card shows them)")
	bundle := fs.String("bundle", "", "restore the images that belong to this database bundle `name`, instead of one index version")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	taken, err := bundleTime(*at, *bundle)
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-images: %v\n", err)
		return 2
	}
	cfg, env, err := loadOffsite(*cfgPath, *envFile)
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-images: %v\n", err)
		return 1
	}
	endpoint := offsiteRegistryEndpoint(*registry, cfg.Registry)
	if endpoint == "" {
		fmt.Fprintf(stderr, "felis offsite fetch-images: [registry] url %q is not the in-cluster registry; pass -registry host:port\n", cfg.Registry.URL)
		return 2
	}
	user, pass, err := registryWriteCredential(*secrets)
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-images: %v\n", err)
		return 2
	}
	ctx, cancel := signalTimeout(6 * time.Hour)
	defer cancel()
	stamp, idx, lost, err := chooseIndex(ctx, env, offsite.ImageIndexes, *at, taken)
	if errors.Is(err, offsite.ErrNoImageIndex) && *at == "" {
		fmt.Fprintln(stdout, "felis offsite fetch-images: the bucket holds no images, so there is nothing to put back")
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis offsite fetch-images: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis offsite fetch-images: restoring registry index %s (%d repositories, %d images) into %s\n",
		stamp, len(idx.Repositories), idx.Images(), endpoint)
	target := newRegistryImages(endpoint, user, pass)
	target.pusher = &imagepush.Pusher{Scheme: "http", Username: user, Password: pass}
	res, err := offsite.FetchImages(ctx, env.bucket, env.key, idx, target, stderr)
	fmt.Fprintf(stdout, "felis offsite fetch-images: %d of %d repositories restored, %d images, %d tags, %d blobs pushed (%s)\n",
		res.Repositories, len(idx.Repositories), res.Manifests, res.Tags, res.BlobsPushed, offsite.HumanBytes(res.BytesPushed))
	res.Unreadable = append(lost, res.Unreadable...)
	return finishFetch("fetch-images", res.FetchProblems, err, stdout, stderr)
}
