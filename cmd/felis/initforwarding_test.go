package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/software"
	"github.com/BurntSushi/toml"
	"sigs.k8s.io/yaml"
)

func TestBrokenPaperGlobalIsKeptAsideAndTheServerStillStarts(t *testing.T) {
	dir := t.TempDir()
	const secret = "s3cret-forwarding-key"
	broken := "proxies:\n  velocity:\n    secret: " + secret + "\n\tmy-setting: [unclosed\n"
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "paper-global.yml"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writePaperGlobal(dir, secret); err != nil {
		t.Fatalf("a malformed paper-global.yml blocks the start: %v", err)
	}
	aside, err := os.ReadFile(filepath.Join(dir, "config", "paper-global.yml.invalid"))
	if err != nil {
		t.Fatalf("the owner's malformed file was not kept: %v", err)
	}
	if !strings.Contains(string(aside), "my-setting: [unclosed") || strings.Contains(string(aside), secret) {
		t.Fatalf("kept file should hold the owner's text without the forwarding secret:\n%s", aside)
	}
	fresh, err := readYAMLMap(filepath.Join(dir, "config", "paper-global.yml"))
	if err != nil {
		t.Fatal(err)
	}
	velocity, _ := fresh["proxies"].(map[string]any)["velocity"].(map[string]any)
	if velocity["secret"] != secret || velocity["enabled"] != true {
		t.Fatalf("regenerated file lacks forwarding: %v", fresh)
	}
}

func TestBrokenForgeForwardingIsKeptAsideAndTheServerStillStarts(t *testing.T) {
	dir := t.TempDir()
	const secret = "s3cret-forwarding-key"
	path := filepath.Join(dir, "config", "proxy-compatible-forge.toml")
	broken := "[forwarding]\nsecret = \"" + secret + "\"\nmy-setting = [unclosed\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writePCFConfig(dir, secret); err != nil {
		t.Fatalf("a malformed proxy-compatible-forge.toml blocks the start: %v", err)
	}
	aside, err := os.ReadFile(path + ".invalid")
	if err != nil {
		t.Fatalf("the owner's malformed file was not kept: %v", err)
	}
	if !strings.Contains(string(aside), "my-setting = [unclosed") || strings.Contains(string(aside), secret) {
		t.Fatalf("kept file should hold the owner's text without the forwarding secret:\n%s", aside)
	}
	var fresh struct {
		Forwarding struct {
			Enabled bool
			Secret  string
		}
	}
	if _, err := toml.DecodeFile(path, &fresh); err != nil {
		t.Fatal(err)
	}
	if !fresh.Forwarding.Enabled || fresh.Forwarding.Secret != secret {
		t.Fatalf("regenerated file lacks forwarding: %+v", fresh)
	}
}

func TestAnUpgradedPaperImportsForwardingAndTheOwnersSettings(t *testing.T) {
	const secret = "current-secret"
	owned := "world-settings:\n  default:\n    feature-seeds:\n      ore: 9007199254740993\n    max-auto-save-chunks-per-tick: 12\n"
	for from, old := range map[string]string{
		"1.12.2": "settings:\n  save-player-data: false\n" + owned,
		"1.16.5": "settings:\n  save-player-data: false\n  velocity-support:\n    enabled: false\n    online-mode: false\n    secret: earlier-secret\n" + owned,
		"":       "",
	} {
		t.Run("from "+from, func(t *testing.T) {
			dir := t.TempDir()
			legacy := filepath.Join(dir, "paper.yml")
			if old != "" {
				if err := os.WriteFile(legacy, []byte(old), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			paper := software.Spec{Type: software.Paper, MinecraftVersion: "1.20.4", Java: 17, Forwarding: software.ForwardingVelocity}
			if _, err := writeSoftwareForwarding(dir, paper, secret); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(legacy)
			if old == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("a new server got a paper.yml to import: %s (%v)", raw, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var imported struct {
				Settings struct {
					SavePlayerData  *bool `json:"save-player-data"`
					VelocitySupport struct {
						Enabled    bool   `json:"enabled"`
						OnlineMode bool   `json:"online-mode"`
						Secret     string `json:"secret"`
					} `json:"velocity-support"`
				} `json:"settings"`
				WorldSettings map[string]struct {
					FeatureSeeds map[string]int64 `json:"feature-seeds"`
					AutoSave     int              `json:"max-auto-save-chunks-per-tick"`
				} `json:"world-settings"`
			}
			if err := yaml.Unmarshal(raw, &imported); err != nil {
				t.Fatal(err)
			}
			if v := imported.Settings.VelocitySupport; !v.Enabled || !v.OnlineMode || v.Secret != secret {
				t.Fatalf("the first start on 1.20.4 turns every player away: %s", raw)
			}
			world := imported.WorldSettings["default"]
			if keep := imported.Settings.SavePlayerData; keep == nil || *keep || world.FeatureSeeds["ore"] != 9007199254740993 || world.AutoSave != 12 {
				t.Fatalf("the owner's settings changed: %s", raw)
			}
		})
	}
}

func TestAnUpgradedPaperKnowsEveryBlockInTheAntiXrayLists(t *testing.T) {
	old := "world-settings:\n  default:\n    anti-xray:\n      enabled: true\n" +
		"      hidden-blocks:\n      - gold_ore\n      - lit_redstone_ore\n      - mob_spawner\n" +
		"      replacement-blocks:\n      - stone\n      - planks\n"
	for forwarding, secret := range map[string]string{"velocity": "current-secret", "none": ""} {
		t.Run("forwarding "+forwarding, func(t *testing.T) {
			dir := t.TempDir()
			legacy := filepath.Join(dir, "paper.yml")
			if err := os.WriteFile(legacy, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(softwareEnv, `{"type":"paper","minecraftVersion":"1.20.4","build":"499","java":17,"forwarding":"`+forwarding+`"}`)
			if _, err := writeForwarding(dir, secret); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(legacy)
			if err != nil {
				t.Fatal(err)
			}
			var imported struct {
				WorldSettings map[string]struct {
					AntiXray struct {
						Enabled     bool     `json:"enabled"`
						Hidden      []string `json:"hidden-blocks"`
						Replacement []string `json:"replacement-blocks"`
					} `json:"anti-xray"`
				} `json:"world-settings"`
			}
			if err := yaml.Unmarshal(raw, &imported); err != nil {
				t.Fatal(err)
			}
			lists := imported.WorldSettings["default"].AntiXray
			if !slices.Equal(lists.Hidden, []string{"gold_ore", "redstone_ore", "spawner"}) || !slices.Equal(lists.Replacement, []string{"stone", "oak_planks"}) {
				t.Fatalf("Paper 1.20.4 stops at a block of 1.12: %s", raw)
			}
			if !lists.Enabled {
				t.Fatalf("the owner's settings changed: %s", raw)
			}
		})
	}
}

func TestPlayersJoinOldBukkitServersCloseTogether(t *testing.T) {
	const written = "settings:\n  connection-throttle: 4000\n  shutdown-message: Bye\n"
	paper := software.Spec{Type: software.Paper, MinecraftVersion: "1.12.2", Java: 8, Forwarding: software.ForwardingNone}
	custom := software.Spec{Type: software.Custom, Jar: "spigot.jar", Java: 8, Forwarding: software.ForwardingNone}
	for name, c := range map[string]struct {
		spec     software.Spec
		old      string
		throttle any
	}{
		"new Paper":              {paper, "", json.Number("-1")},
		"Paper started before":   {paper, written, json.Number("-1")},
		"Spigot started before":  {custom, written, json.Number("-1")},
		"wait the owner chose":   {paper, strings.Replace(written, "4000", "1500", 1), json.Number("1500")},
		"custom jar, no Bukkit":  {custom, "", nil},
		"file the owner damaged": {paper, "settings: [unclosed\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "bukkit.yml")
			if c.old != "" {
				if err := os.WriteFile(path, []byte(c.old), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := writeSoftwareForwarding(dir, c.spec, "current-secret"); err != nil {
				t.Fatal(err)
			}
			if c.throttle == nil {
				if got, _ := os.ReadFile(path); string(got) != c.old {
					t.Fatalf("bukkit.yml became %q", got)
				}
				return
			}
			root, err := readYAMLMap(path)
			if err != nil {
				t.Fatal(err)
			}
			settings := childMap(root, "settings")
			if settings["connection-throttle"] != c.throttle {
				t.Fatalf("throttle is %v", settings["connection-throttle"])
			}
			if c.old != "" && settings["shutdown-message"] != "Bye" {
				t.Fatalf("the owner's settings changed: %v", root)
			}
		})
	}
}

func TestCustomJarGetsTheRotatedSecretAndKeepsItsOtherConfiguration(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "config", "paper-global.yml")
	untouched := map[string]string{
		filepath.Join(dir, "paper.yml"):                             "# mine\nsettings:\n  velocity-support:\n    enabled: false\n    secret: own\n",
		filepath.Join(dir, "config", "proxy-compatible-forge.toml"): "[forwarding]\nenabled = true\nmy-setting = [unclosed\n",
	}
	for path, content := range untouched {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	enabled := "proxies:\n  velocity:\n    enabled: true\n    online-mode: true\n    secret: before-rotation\nmisc:\n  max-joins-per-tick: 7\n"
	if err := os.WriteFile(global, []byte(enabled), 0o644); err != nil {
		t.Fatal(err)
	}

	custom := software.Spec{Type: software.Custom, Jar: "server.jar", Java: 21, Forwarding: software.ForwardingNone}
	if _, err := writeSoftwareForwarding(dir, custom, "after-rotation"); err != nil {
		t.Fatalf("the custom jar cannot start: %v", err)
	}

	root, err := readYAMLMap(global)
	if err != nil {
		t.Fatal(err)
	}
	velocity, _ := childMap(root, "proxies")["velocity"].(map[string]any)
	if velocity["secret"] != "after-rotation" || velocity["online-mode"] != true {
		t.Fatalf("the server refuses every player after a rotation: %v", root)
	}
	if joins := childMap(root, "misc")["max-joins-per-tick"]; joins != json.Number("7") {
		t.Fatalf("the owner's setting was lost: %v", root)
	}
	for path, want := range untouched {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s changed to %q (%v)", path, got, err)
		}
	}
}
