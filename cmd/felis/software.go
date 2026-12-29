package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"felis.lolicon.best/internal/artifactcache"
	"felis.lolicon.best/internal/rcon"
	"felis.lolicon.best/internal/software"
	"golang.org/x/net/http/httpproxy"
)

// These must match the environment internal/operator gives a runtime-image server.
const (
	softwareEnv      = "FELIS_SOFTWARE"
	worldSeedEnv     = "FELIS_WORLD_SEED"
	artifactCacheEnv = "FELIS_ARTIFACT_CACHE"
	// gamePort must match internal/operator.GamePort.
	gamePort = 25565

	fabricEarlySendEnv = "FABRIC_PROXY_HACK_EARLY_SEND"
)

// whitelistKey finds white-list with every separator the properties format allows.
var whitelistKey = regexp.MustCompile(`(?m)^[ \t\f]*white-list[ \t\f=:]`)

// readSoftwareSpec decodes the spec the operator passes in FELIS_SOFTWARE.
func readSoftwareSpec() (software.Spec, error) {
	raw := os.Getenv(softwareEnv)
	if raw == "" {
		return software.Spec{}, fmt.Errorf("%s is not set: this container only runs in a server built from the runtime image", softwareEnv)
	}
	var s software.Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return software.Spec{}, fmt.Errorf("%s: %w", softwareEnv, err)
	}
	return s, s.Validate()
}

// javaBinary prefers $JAVA_HOME/bin/java, which the Temurin images set, over the first java on PATH.
func javaBinary() (string, error) {
	if home := os.Getenv("JAVA_HOME"); home != "" {
		p := filepath.Join(home, "bin", "java")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return exec.LookPath("java")
}

// Install software as the game UID without capabilities or runtime secrets.
func cmdInstallServer(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install-server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", defaultForwardingDataDir, "server data directory")
	cache := fs.String("cache", os.Getenv(artifactCacheEnv), "artifact cache base URL (empty downloads directly)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	spec, err := readSoftwareSpec()
	if err != nil {
		fmt.Fprintf(stderr, "felis install-server: %v\n", err)
		return 2
	}
	// Before levelName, because a lost world name would send the game into a new world.
	if err := restoreSettings(*dataDir, stdout); err != nil {
		fmt.Fprintf(stderr, "felis install-server: %v\n", err)
		return 1
	}
	java, _ := javaBinary()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fetch := &artifactcache.Client{CacheURL: *cache, Log: stdout}
	proxy := fetch.Tunnel(ctx)
	fetch.Direct = &http.Client{Timeout: artifactcache.DefaultTimeout, Transport: software.ProxyTransport(proxy)}
	in := &software.Installer{
		DataDir:   *dataDir,
		LevelName: levelName(*dataDir),
		Resolver:  &software.Resolver{HTTP: software.CatalogClient(proxy)},
		Fetch:     fetch,
		Proxy:     proxy,
		Java:      java,
		Log:       stdout,
	}
	launch, err := in.Install(ctx, spec)
	if err != nil {
		fmt.Fprintf(stderr, "felis install-server: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis install-server: ready to start %s\n", describeLaunch(*launch))
	return 0
}

func levelName(dataDir string) string {
	content, err := os.ReadFile(filepath.Join(dataDir, "server.properties"))
	if err != nil {
		return "world"
	}
	if name, _ := propertyValue(content, "level-name"); name != "" {
		return unescapeProperty(name)
	}
	return "world"
}

// unescapeProperty decodes the \x and \uXXXX escapes the game writes in server.properties.
func unescapeProperty(v string) string {
	var units []uint16
	for v != "" {
		if v[0] == '\\' && len(v) > 1 {
			if v[1] == 'u' && len(v) >= 6 {
				if u, err := strconv.ParseUint(v[2:6], 16, 16); err == nil {
					units, v = append(units, uint16(u)), v[6:]
					continue
				}
			}
			v = v[1:]
		}
		r, size := utf8.DecodeRuneInString(v)
		units, v = utf16.AppendRune(units, r), v[size:]
	}
	return string(utf16.Decode(units))
}

// escapeProperty writes v in ASCII, because the game reads server.properties as ISO-8859-1 before 1.20.
func escapeProperty(v string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(v)) {
		switch {
		case u == '\\':
			b.WriteString(`\\`)
		case u < ' ' || u > '~':
			fmt.Fprintf(&b, `\u%04x`, u)
		default:
			b.WriteByte(byte(u))
		}
	}
	return b.String()
}

func describeLaunch(l software.Launch) string {
	switch {
	case l.Jar != "":
		return l.Jar
	case l.MainClass != "":
		return l.MainClass
	default:
		return strings.Join(l.Args, " ")
	}
}

func cmdLaunch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("launch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", defaultForwardingDataDir, "server data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	spec, err := readSoftwareSpec()
	if err != nil {
		fmt.Fprintf(stderr, "felis launch: %v\n", err)
		return 2
	}
	rec, err := software.ReadRecord(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "felis launch: %v\n", err)
		return 1
	}
	if rec == nil || rec.Plan.Spec.Key() != spec.Key() {
		fmt.Fprintln(stderr, "felis launch: the server software is not installed for this spec; the install step has not run")
		return 1
	}
	if err := writeServerSettings(*dataDir, os.Getenv(worldSeedEnv), os.Getenv("RCON_PORT"), os.Getenv("RCON_PASSWORD")); err != nil {
		fmt.Fprintf(stderr, "felis launch: %v\n", err)
		return 1
	}
	hibernates := os.Getenv("FELIS_HIBERNATE") == "1"
	if err := writeWatchdog(*dataDir, hibernates); err != nil {
		fmt.Fprintf(stderr, "felis launch: %v\n", err)
		return 1
	}
	flags := os.Getenv("JAVA_FLAGS")
	if hibernates {
		// Paper's own watchdog has no server.properties switch, only this property.
		flags = strings.TrimSpace(flags + " -Ddisable.watchdog=true")
	}
	if software.MayLoseRCON(spec) {
		flags = strings.TrimSpace(flags + " " + rconStartAgentFlag())
	}
	java, err := javaBinary()
	if err != nil {
		fmt.Fprintf(stderr, "felis launch: no java in this image: %v\n", err)
		return 1
	}
	argv := launchArgv(java, rec.Launch, os.Getenv("JAVA_MEMORY"), flags, fs.Args())
	env := launchEnv(os.Environ(), spec)
	if err := os.Chdir(*dataDir); err != nil {
		fmt.Fprintf(stderr, "felis launch: %v\n", err)
		return 1
	}
	if software.Log4ShellOpen(spec) {
		fmt.Fprintf(stdout, "felis launch: WARNING: Paper %s build %s is open to Log4Shell (CVE-2021-44228), which lets players run code on the server; change the server software to a newer build\n",
			spec.MinecraftVersion, spec.Build)
	}
	fmt.Fprintf(stdout, software.LaunchLine+"%s %s on Java %d\n", spec.Type, spec.MinecraftVersion, spec.Java)
	if err := syscall.Exec(java, argv, env); err != nil {
		fmt.Fprintf(stderr, "felis launch: exec java: %v\n", err)
		return 1
	}
	return 0
}

// rconStartAgentJar lies beside the felis binary in a server's pod.
const rconStartAgentJar = "rcon-start.jar"

// rconStartAgentFlag is empty where install-self found no agent in the felis image.
func rconStartAgentFlag() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	jar := filepath.Join(filepath.Dir(self), rconStartAgentJar)
	if _, err := os.Stat(jar); err != nil {
		return ""
	}
	return "-javaagent:" + jar
}

// quitPatience keeps part of the default grace period for SIGTERM, in case the game ignores its stop command.
const quitPatience = 4 * time.Minute

// cmdQuitGame is the preStop hook of game versions that hang on SIGTERM; it sends the stop command and ends together with the container.
func cmdQuitGame(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("quit-game", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	conn, err := rcon.Dial(net.JoinHostPort("127.0.0.1", os.Getenv("RCON_PORT")), os.Getenv("RCON_PASSWORD"), 5*time.Second)
	if err != nil {
		fmt.Fprintf(stderr, "felis quit-game: %v\n", err)
		return 1
	}
	if _, err := conn.Execute("stop"); err != nil {
		fmt.Fprintf(stderr, "felis quit-game: %v\n", err)
	}
	// The game waits for every RCON session to end before it exits.
	_ = conn.Close()
	time.Sleep(quitPatience)
	return 0
}

// launchArgv orders java's argv: heap, the exit on an exhausted heap, owner flags, platform JVM arguments, launch target, game arguments, then the spec's args.
func launchArgv(java string, l software.Launch, memory, flags string, extra []string) []string {
	argv := []string{java}
	if memory != "" {
		argv = append(argv, "-Xmx"+memory)
	}
	argv = append(argv, "-XX:+ExitOnOutOfMemoryError")
	argv = append(argv, strings.Fields(flags)...)
	argv = append(argv, l.JVMArgs...)
	switch {
	case l.Jar != "":
		// "./" keeps java from reading a jar name that starts with "-" as an option.
		argv = append(argv, "-jar", "./"+l.Jar)
	case l.MainClass != "":
		if len(l.Classpath) > 0 {
			argv = append(argv, "-cp", strings.Join(l.Classpath, string(os.PathListSeparator)))
		}
		argv = append(argv, l.MainClass)
	default:
		argv = append(argv, l.Args...)
	}
	argv = append(argv, l.GameArgs...)
	return append(argv, extra...)
}

// FabricProxy-Lite reads forwarding configuration from the environment and disables incompatible chat signatures.
func launchEnv(env []string, s software.Spec) []string {
	if s.Forwarding != software.ForwardingVelocity || (s.Type != software.Fabric && s.Type != software.Quilt) {
		return env
	}
	secret := os.Getenv(forwardingSecretEnv)
	if secret == "" {
		return env
	}
	env = append(env, "FABRIC_PROXY_SECRET="+secret, "FABRIC_PROXY_HACK_MESSAGE_CHAIN=true")
	// LuckPerms and similar mods read the player's UUID before the login query, which Quilt's networking API cannot send early.
	if _, set := os.LookupEnv(fabricEarlySendEnv); s.Type == software.Fabric && !set {
		env = append(env, fabricEarlySendEnv+"=true")
	}
	return env
}

func writeServerSettings(dataDir, worldSeed, rconPort, rconPassword string) error {
	if err := writeFileMode(filepath.Join(dataDir, "eula.txt"), []byte("eula=true\n")); err != nil {
		return err
	}
	path := filepath.Join(dataDir, "server.properties")
	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	// The game writes level-seed at its first start, so a later change or removal of the seed stays.
	if _, set := propertyValue(content, "level-seed"); !set && worldSeed != "" {
		content = upsertProperty(content, "level-seed", escapeProperty(worldSeed))
	}
	content = upsertProperty(content, "server-port", strconv.Itoa(gamePort))
	content = proxiedProperties(content)
	if rconPassword != "" {
		if rconPort == "" {
			rconPort = "25575"
		}
		content = upsertProperty(content, "enable-rcon", "true")
		content = upsertProperty(content, "rcon.port", rconPort)
		content = upsertProperty(content, "rcon.password", rconPassword)
		// The platform's own RCON commands stay out of operators' chat and the log.
		content = upsertProperty(content, "broadcast-rcon-to-ops", "false")
	} else {
		content = upsertProperty(content, "enable-rcon", "false")
	}
	return writeFileMode(path, content)
}

// Copy felis into the shared emptyDir so the runtime image can remain an upstream Java image.
func cmdInstallSelf(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install-self", flag.ContinueOnError)
	fs.SetOutput(stderr)
	to := fs.String("to", "/felis/bin", "directory to copy the felis binary into")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "felis install-self: %v\n", err)
		return 1
	}
	if err := copyFileMode(self, filepath.Join(*to, "felis"), 0o555); err != nil {
		fmt.Fprintf(stderr, "felis install-self: %v\n", err)
		return 1
	}
	for _, file := range []string{imageCABundle, imageRconStartAgent} {
		if _, err := os.Stat(file); err != nil {
			continue
		}
		if err := copyFileMode(file, filepath.Join(*to, filepath.Base(file)), 0o444); err != nil {
			fmt.Fprintf(stderr, "felis install-self: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "felis install-self: copied to %s\n", filepath.Join(*to, "felis"))
	return 0
}

const (
	// Runtime images without a CA bundle reach TLS endpoints through a copy of this one, named by SSL_CERT_FILE.
	imageCABundle       = "/etc/ssl/certs/ca-certificates.crt"
	imageRconStartAgent = "/usr/local/share/felis/" + rconStartAgentJar
)

func copyFileMode(src, dest string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// downloadProxyEnv holds the proxy given at installation, which felis-api and the artifact cache download through.
const downloadProxyEnv = "FELIS_DOWNLOAD_PROXY"

// downloadProxy reads the proxy as https_proxy is read, where the scheme may be left out.
func downloadProxy() *url.URL {
	config := httpproxy.Config{HTTPSProxy: os.Getenv(downloadProxyEnv)}
	proxy, _ := config.ProxyFunc()(&url.URL{Scheme: "https", Host: "api.modrinth.com"})
	return proxy
}

func cmdArtifactCache(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("artifact-cache", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", ":8090", "address to serve the cache on")
	dir := fs.String("dir", "/cache", "directory the cache keeps its files in")
	maxBytes := fs.Int64("max-bytes", 0, "evict the least recently used files beyond this many bytes (0 keeps everything)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	proxy := downloadProxy()
	c := &artifactcache.Cache{
		Dir:      *dir,
		MaxBytes: *maxBytes,
		Upstream: &http.Client{Timeout: artifactcache.DefaultTimeout, Transport: software.ProxyTransport(proxy)},
		Proxy:    proxy,
		Log:      log,
	}
	if err := c.Init(); err != nil {
		fmt.Fprintf(stderr, "felis artifact-cache: %v\n", err)
		return 1
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           c,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Info("artifact cache listening", "addr", *listen, "dir", *dir, "maxBytes", *maxBytes)
	if err := serveUntilSignal(srv, 10*time.Second); err != nil {
		fmt.Fprintf(stderr, "felis artifact-cache: %v\n", err)
		return 1
	}
	return 0
}

// vanillaMaxTickTime is the game's default watchdog limit in milliseconds.
const vanillaMaxTickTime = "60000"

// savedMaxTickTime holds the owner's max-tick-time while hibernation keeps the watchdog off.
var savedMaxTickTime = filepath.FromSlash(software.ManagedDir + "/max-tick-time")

// writeWatchdog turns the game's hang watchdog off while a server hibernates, since a long freeze looks like a hang to it.
func writeWatchdog(dataDir string, off bool) error {
	path := filepath.Join(dataDir, "server.properties")
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	saved := filepath.Join(dataDir, savedMaxTickTime)
	current, set := propertyValue(content, "max-tick-time")
	if off {
		if current == "-1" {
			return nil
		}
		if !set {
			current = vanillaMaxTickTime
		}
		if err := writeFileMode(saved, []byte(current)); err != nil {
			return err
		}
		return writeFileMode(path, upsertProperty(content, "max-tick-time", "-1"))
	}
	prior, err := os.ReadFile(saved)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", saved, err)
	}
	if current == "-1" {
		if err := writeFileMode(path, upsertProperty(content, "max-tick-time", strings.TrimSpace(string(prior)))); err != nil {
			return err
		}
	}
	return os.Remove(saved)
}

// propertyValue is the last value server.properties gives key, as the game reads it.
func propertyValue(content []byte, key string) (value string, set bool) {
	for _, line := range strings.Split(string(content), "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			value, set = strings.TrimSpace(v), true
		}
	}
	return value, set
}
