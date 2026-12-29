package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"felis.lolicon.best/internal/software"
	"github.com/BurntSushi/toml"
	"sigs.k8s.io/yaml"
)

// forwardingSecretEnv must match internal/operator.envForwardingSecret.
const forwardingSecretEnv = "FELIS_FORWARDING_SECRET"

// Keep the forwarding data directory aligned with the operator's world mount.
const defaultForwardingDataDir = "/data"

// The game UID needs owner read/write access to regenerate these configuration files.
const (
	fwdFileMode os.FileMode = 0o644
	fwdDirMode  os.FileMode = 0o755
)

// Merge forwarding settings only; an empty optional secret leaves configuration unchanged.
func cmdInitForwarding(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init-forwarding", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", defaultForwardingDataDir, "server data directory (Paper working dir)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := restoreSettings(*dataDir, stdout); err != nil {
		fmt.Fprintf(stderr, "felis init-forwarding: %v\n", err)
		return 1
	}
	wrote, err := writeForwarding(*dataDir, os.Getenv(forwardingSecretEnv))
	if err != nil {
		fmt.Fprintf(stderr, "felis init-forwarding: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis init-forwarding: %s\n", wrote)
	if err := keepSettings(*dataDir); err != nil {
		fmt.Fprintf(stderr, "felis init-forwarding: could not keep a copy of the settings: %v\n", err)
	}
	return 0
}

func writeForwarding(dataDir, secret string) (string, error) {
	if os.Getenv(softwareEnv) == "" {
		if secret == "" {
			return "no forwarding secret set; leaving config untouched", nil
		}
		return "wrote Velocity modern-forwarding config", writePaperForwarding(dataDir, secret)
	}
	spec, err := readSoftwareSpec()
	if err != nil {
		return "", err
	}
	if err := renameOldBlocks(dataDir, spec); err != nil {
		return "", err
	}
	return writeSoftwareForwarding(dataDir, spec, secret)
}

// presentBlockNames maps names from before Minecraft 1.13 that owners hide from X-ray clients.
var presentBlockNames = map[string]string{
	"lit_redstone_ore": "redstone_ore",
	"log":              "oak_log",
	"log2":             "acacia_log",
	"mob_spawner":      "spawner",
	"monster_egg":      "infested_stone",
	"nether_brick":     "nether_bricks",
	"planks":           "oak_planks",
	"quartz_ore":       "nether_quartz_ore",
	"stonebrick":       "stone_bricks",
	"web":              "cobweb",
}

// renameOldBlocks updates the anti-xray lists in paper.yml, because Paper 1.19 and newer import the file and stop at an unknown block name.
func renameOldBlocks(dataDir string, s software.Spec) error {
	if s.Type != software.Paper && s.Type != software.Purpur || !software.AtLeast(s.MinecraftVersion, "1.19") {
		return nil
	}
	path := filepath.Join(dataDir, "paper.yml")
	root, err := readYAMLMap(path)
	if errors.Is(err, errBrokenYAML) {
		return nil
	}
	if err != nil {
		return err
	}
	renamed := 0
	worlds, _ := root["world-settings"].(map[string]any)
	for _, world := range worlds {
		settings, _ := world.(map[string]any)
		antiXray, _ := settings["anti-xray"].(map[string]any)
		for _, list := range []string{"hidden-blocks", "replacement-blocks"} {
			blocks, _ := antiXray[list].([]any)
			renamed += renameBlocks(blocks)
		}
	}
	if renamed == 0 {
		return nil
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return writeFileMode(path, out)
}

// renameBlocks changes the list in place and returns the number of renamed blocks.
func renameBlocks(blocks []any) int {
	renamed := 0
	for i, block := range blocks {
		name, _ := block.(string)
		if present, old := presentBlockNames[name]; old {
			blocks[i] = present
			renamed++
		}
	}
	return renamed
}

// writePaperForwarding writes the config surfaces of an image whose Paper version is unknown.
func writePaperForwarding(dataDir, secret string) error {
	if err := writePaperGlobalAndLegacy(dataDir, secret); err != nil {
		return err
	}
	return writeProxiedProperties(dataDir)
}

// writePaperGlobalAndLegacy also updates, but never creates, paper.yml, because Paper 1.19 and newer import one they find over paper-global.yml.
func writePaperGlobalAndLegacy(dataDir, secret string) error {
	if err := writePaperGlobal(dataDir, secret); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dataDir, "paper.yml")); err != nil {
		return nil
	}
	return writeLegacyPaperYML(dataDir, secret)
}

// writePaperGlobal merges the proxies.velocity block into config/paper-global.yml and keeps every other key.
func writePaperGlobal(dataDir, secret string) error {
	dir := filepath.Join(dataDir, "config")
	if err := os.MkdirAll(dir, fwdDirMode); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	// Chmod brings an existing directory back to fwdDirMode, which MkdirAll leaves alone.
	if err := os.Chmod(dir, fwdDirMode); err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}

	path := filepath.Join(dir, "paper-global.yml")
	root, err := readOrSetAsideYAML(path, secret)
	if err != nil {
		return err
	}
	setVelocity(root, secret)
	out, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return writeFileMode(path, out)
}

// Paper trusts proxy verification; server.properties must disable backend reauthentication.
func setVelocity(root map[string]any, secret string) {
	velocity := childMap(childMap(root, "proxies"), "velocity")
	velocity["enabled"] = true
	velocity["online-mode"] = true
	velocity["secret"] = secret
}

// Replace absent or non-map child values using YAML's map[string]any representation.
func childMap(parent map[string]any, key string) map[string]any {
	if m, ok := parent[key].(map[string]any); ok {
		return m
	}
	m := map[string]any{}
	parent[key] = m
	return m
}

// proxiedProperties sets what the proxy relies on: it authenticates players itself, asks for the protocol version and connects to the pod's address.
func proxiedProperties(content []byte) []byte {
	content = upsertProperty(content, "online-mode", "false")
	content = upsertProperty(content, "enable-status", "true")
	// Behind the proxy, Paper's default refuses the chat of players whose key Mojang did not sign: third-party accounts and older clients.
	if _, set := propertyValue(content, "enforce-secure-profile"); !set {
		content = upsertProperty(content, "enforce-secure-profile", "false")
	}
	// Minecraft 26.3 and later turn the whitelist on when the key is missing.
	if !whitelistKey.Match(content) {
		content = upsertProperty(content, "white-list", "false")
	}
	return upsertProperty(content, "server-ip", "")
}

func writeProxiedProperties(dataDir string) error {
	path := filepath.Join(dataDir, "server.properties")
	var content []byte
	if b, err := os.ReadFile(path); err == nil {
		content = b
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return writeFileMode(path, proxiedProperties(content))
}

// upsertProperty preserves unrelated lines and ignores commented assignments.
func upsertProperty(content []byte, key, value string) []byte {
	want := key + "=" + value
	prefix := key + "="
	lines := strings.Split(string(content), "\n")
	found := false
	for i, ln := range lines {
		if strings.HasPrefix(ln, prefix) {
			lines[i] = want
			found = true
		}
	}
	if found {
		return []byte(strings.Join(lines, "\n"))
	}
	body := string(content)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return []byte(body + want + "\n")
}

// writeFileMode replaces path whole, so a full volume leaves the previous file in place.
func writeFileMode(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := writeSynced(tmp, data); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fwdFileMode)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	// The umask narrows the mode a new file is created with.
	if err := f.Chmod(fwdFileMode); err != nil {
		return err
	}
	return f.Sync()
}

// Fabric and Quilt read the secret from the environment, so only the Paper and Forge families need files written.
func writeSoftwareForwarding(dataDir string, s software.Spec, secret string) (string, error) {
	if secret == "" {
		return "no forwarding secret set; leaving config untouched", nil
	}
	if s.Type == software.Custom {
		if _, err := os.Stat(filepath.Join(dataDir, "bukkit.yml")); err == nil {
			if err := liftConnectionThrottle(dataDir); err != nil {
				return "", err
			}
		}
		return renewForwardingSecret(dataDir, secret)
	}
	if s.Forwarding != software.ForwardingVelocity {
		if s.Type == software.Paper {
			if err := liftConnectionThrottle(dataDir); err != nil {
				return "", err
			}
		}
		return "this server takes no forwarding; players join under offline-mode UUIDs", nil
	}
	switch s.Type {
	case software.Paper, software.Purpur:
		if software.AtLeast(s.MinecraftVersion, "1.19") {
			return "wrote Velocity modern-forwarding config to config/paper-global.yml", writePaperGlobalAndLegacy(dataDir, secret)
		}
		return "wrote Velocity modern-forwarding config to paper.yml", writeLegacyPaperYML(dataDir, secret)
	case software.Forge, software.NeoForge:
		return "wrote Velocity modern-forwarding config to config/proxy-compatible-forge.toml", writePCFConfig(dataDir, secret)
	case software.Fabric, software.Quilt:
		return "FabricProxy-Lite reads the forwarding secret from the environment", nil
	case software.Vanilla:
		return "this server takes no forwarding", nil
	default:
		return "", fmt.Errorf("unsupported software type %q for Velocity forwarding", s.Type)
	}
}

// liftConnectionThrottle replaces Bukkit's default wait between two joins from one address, since every player comes from the proxy's.
func liftConnectionThrottle(dataDir string) error {
	path := filepath.Join(dataDir, "bukkit.yml")
	root, err := readYAMLMap(path)
	if errors.Is(err, errBrokenYAML) {
		return nil
	}
	if err != nil {
		return err
	}
	settings := childMap(root, "settings")
	if wait, set := settings["connection-throttle"]; set && wait != json.Number("4000") {
		return nil
	}
	settings["connection-throttle"] = -1
	out, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return writeFileMode(path, out)
}

// renewForwardingSecret puts the current secret into the config files of a custom jar that already have Velocity forwarding on.
func renewForwardingSecret(dataDir, secret string) (string, error) {
	var renewed []string
	for _, c := range []struct{ file, parent, section string }{
		{"config/paper-global.yml", "proxies", "velocity"},
		{"paper.yml", "settings", "velocity-support"},
		{"config/proxy-compatible-forge.toml", "", "forwarding"},
	} {
		changed, err := renewSecretIn(filepath.Join(dataDir, c.file), c.parent, c.section, secret)
		if err != nil {
			return "", err
		}
		if changed {
			renewed = append(renewed, c.file)
		}
	}
	if len(renewed) == 0 {
		return "this custom jar has no Velocity forwarding secret to renew", nil
	}
	return "renewed the forwarding secret in " + strings.Join(renewed, ", "), nil
}

// renewSecretIn leaves a file alone that is missing, unreadable, has forwarding off or already holds the secret.
func renewSecretIn(path, parent, section, secret string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	isTOML := strings.HasSuffix(path, ".toml")
	root := map[string]any{}
	if isTOML {
		_, err = toml.Decode(string(raw), &root)
	} else {
		err = yaml.Unmarshal(raw, &root, exactNumbers)
	}
	if err != nil {
		return false, nil
	}
	node := root
	if parent != "" {
		node, _ = root[parent].(map[string]any)
	}
	velocity, _ := node[section].(map[string]any)
	if on, _ := velocity["enabled"].(bool); !on || velocity["secret"] == secret {
		return false, nil
	}
	velocity["secret"] = secret
	if !isTOML {
		out, err := yaml.Marshal(root)
		if err != nil {
			return false, fmt.Errorf("marshal %s: %w", path, err)
		}
		return true, writeFileMode(path, out)
	}
	var buf strings.Builder
	if err := toml.NewEncoder(&buf).Encode(root); err != nil {
		return false, fmt.Errorf("encode %s: %w", path, err)
	}
	return true, writeFileMode(path, []byte(buf.String()))
}

// readYAMLMap is the YAML mapping at path, empty when the file is missing or holds an empty document.
func readYAMLMap(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(raw, &root, exactNumbers); err != nil {
		return nil, fmt.Errorf("parse existing %s: %w: %v", path, errBrokenYAML, err)
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

// exactNumbers keeps every digit of the owner's numbers, such as 64-bit seeds.
func exactNumbers(d *json.Decoder) *json.Decoder {
	d.UseNumber()
	return d
}

var errBrokenYAML = errors.New("not valid YAML")

// readOrSetAsideYAML moves a file the server would refuse to start on to path.invalid, without the secret, and starts from an empty mapping.
func readOrSetAsideYAML(path, secret string) (map[string]any, error) {
	root, err := readYAMLMap(path)
	if !errors.Is(err, errBrokenYAML) {
		return root, err
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, fmt.Errorf("read %s: %w", path, readErr)
	}
	return map[string]any{}, setAside(path, secret, raw, err)
}

func setAside(path, secret string, raw []byte, cause error) error {
	if err := writeFileMode(path+".invalid", []byte(strings.ReplaceAll(string(raw), secret, ""))); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "felis init-forwarding: %v; moved it to %s.invalid and wrote a fresh file\n", cause, filepath.Base(path))
	return nil
}

// writeLegacyPaperYML merges settings.velocity-support into paper.yml, where Paper 1.13 to 1.18 keep it.
func writeLegacyPaperYML(dataDir, secret string) error {
	path := filepath.Join(dataDir, "paper.yml")
	root, err := readOrSetAsideYAML(path, secret)
	if err != nil {
		return err
	}
	vs := childMap(childMap(root, "settings"), "velocity-support")
	vs["enabled"] = true
	vs["online-mode"] = true
	vs["secret"] = secret
	out, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return writeFileMode(path, out)
}

// writePCFConfig merges Proxy Compatible Forge's [forwarding] table; Forge fills in any key the file leaves out.
func writePCFConfig(dataDir, secret string) error {
	dir := filepath.Join(dataDir, "config")
	if err := os.MkdirAll(dir, fwdDirMode); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	path := filepath.Join(dir, "proxy-compatible-forge.toml")
	root := map[string]any{}
	if existing, err := os.ReadFile(path); err == nil {
		if _, err := toml.Decode(string(existing), &root); err != nil {
			if err := setAside(path, secret, existing, fmt.Errorf("parse existing %s: %w", path, err)); err != nil {
				return err
			}
			root = map[string]any{}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	fwd := childMap(root, "forwarding")
	fwd["enabled"] = true
	fwd["mode"] = "MODERN"
	fwd["secret"] = secret
	var buf strings.Builder
	if err := toml.NewEncoder(&buf).Encode(root); err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return writeFileMode(path, []byte(buf.String()))
}
