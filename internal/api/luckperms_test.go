package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// lossyConsole carries LuckPerms' lines as RCON does: a reply holds those written while its command runs, and those in between are lost.
type lossyConsole struct {
	Console
	answers map[string][]string
	pending []string
	rand    *rand.Rand
}

func (c *lossyConsole) RunCommand(_ context.Context, _, command string) (string, error) {
	time.Sleep(time.Millisecond)
	c.pending = append(c.pending, c.answer(command)...)
	reply := c.write()
	c.write()
	if command == "list" {
		reply = "There are 0 of a max of 20 players online: \n" + reply
	}
	return reply, nil
}

// answer lists the entries backwards when the command ends in "!", each still in front of its own expiry.
func (c *lossyConsole) answer(command string) []string {
	forward, backwards := strings.CutSuffix(command, " !")
	lines := slices.Clone(c.answers[forward])
	if !backwards || len(lines) == 0 {
		return lines
	}
	slices.Reverse(lines[1:])
	for i := 1; i < len(lines)-1; i++ {
		if strings.Contains(lines[i], "expires in") {
			lines[i], lines[i+1] = lines[i+1], lines[i]
			i++
		}
	}
	return lines
}

func (c *lossyConsole) write() string {
	n := min(c.rand.IntN(5), len(c.pending))
	lines := strings.Join(c.pending[:n], "\n")
	c.pending = c.pending[n:]
	return lines
}

func (c *lossyConsole) RunExclusive(ctx context.Context, name string, fn func(run runCommandFunc) error) error {
	return fn(func(command string) (string, error) { return c.RunCommand(ctx, name, command) })
}

func TestLuckPermsUndoRestoresOnlyWhatWasRead(t *testing.T) {
	const (
		parents     = "lp user Notch parent info 1"
		permissions = "lp user Notch permission info 1"
		noParents   = "§7§l[§bL§3P§7]§r §bnotch§a does not have any parents defined."
		noNodes     = "§7§l[§bL§3P§7]§r §bnotch§a does not have any permissions set."
		joinedStaff = "§7§l[§bL§3P§7]§r §anotch now inherits permissions from staff in context global."
		unsetFly    = `{"action":"unset","player":"Notch","node":"essentials.fly"}`
	)
	header := func(title string, entries int) string {
		return fmt.Sprintf("§7§l[§bL§3P§7]§r §bnotch's %s:  §7(page §f1§7 of §f1§7 - §f%d§7 entries)", title, entries)
	}
	addStaff := `{"action":"add","player":"Notch","group":"staff"}`
	cases := []struct {
		name, path, body string
		answers          map[string][]string
		result           string
		undo             any
	}{
		{"new member", "group", addStaff, map[string][]string{
			parents: {noParents}, permissions: {noNodes},
			"lp user Notch parent add staff": {joinedStaff},
		}, "changed", map[string]any{"action": "remove"}},
		{"already a member", "group", addStaff, map[string][]string{
			parents:                          {header("Parents", 1), "§3>§r §astaff§r"},
			permissions:                      {noNodes},
			"lp user Notch parent add staff": {"§7§l[§bL§3P§7]§r §bnotch§a already inherits from staff in context global."},
		}, "unchanged", nil},
		{"groups never read", "group", addStaff, map[string][]string{
			parents: {"§7§l[§bL§3P§7]§r §7Another command is being executed, waiting for it to finish..."}, permissions: {noNodes},
			"lp user Notch parent add staff": {joinedStaff},
		}, "changed", nil},
		{"groups of another player", "group", addStaff, map[string][]string{
			parents: {"§7§l[§bL§3P§7]§r §balex§a does not have any parents defined."}, permissions: {noNodes},
			"lp user Notch parent add staff": {joinedStaff},
		}, "changed", nil},
		{"an entry that never arrives", "group", addStaff, map[string][]string{
			parents:                          {header("Parents", 2), "§3>§r §adefault§r"},
			permissions:                      {noNodes},
			"lp user Notch parent add staff": {joinedStaff},
		}, "changed", nil},
		{"removed denial among other entries", "permission", unsetFly, map[string][]string{
			parents: {header("Parents", 2), "§3>§r §adefault§r", "§3>§r §astaff§r"},
			permissions: {
				header("Permissions", 4), "§3>§r §aessentials.home§r", "§3>§r §cessentials.warp§r §8(§7world=§fworld_nether§8)",
				"§3>§r §cessentials.fly§r", "§3>§r §aessentials.back§r", "§2-    expires in 2 hours",
			},
			"lp user Notch permission unset essentials.fly":     {"§7§l[§bL§3P§7]§r §aUnset essentials.fly for notch in context global."},
			"lp user Notch permission unsettemp essentials.fly": {"§7§l[§bL§3P§7]§r §bnotch§a does not have essentials.fly set temporarily in context global."},
		}, "changed", map[string]any{"action": "set", "value": false}},
		{"removed temporary permission", "permission", unsetFly, map[string][]string{
			parents:     {noParents},
			permissions: {header("Permissions", 1), "§3>§r §aessentials.fly§r", "§2-    expires in 2 hours"},
			"lp user Notch permission unset essentials.fly":     {"§7§l[§bL§3P§7]§r §bnotch§a does not have essentials.fly set in context global."},
			"lp user Notch permission unsettemp essentials.fly": {"§7§l[§bL§3P§7]§r §aUnset temporary permission essentials.fly for notch in context global."},
		}, "changed", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for seed := range uint64(20) {
				synctest.Test(t, func(t *testing.T) {
					api, _, _, _ := mkAccess(t)
					api.External = staticExternal{p: accessOwner}
					api.Console = &lossyConsole{answers: tc.answers, rand: rand.New(rand.NewPCG(seed, 0))}
					w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/"+tc.path, tc.body, nil)
					var got struct {
						Result string `json:"result"`
						Undo   any    `json:"undo"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
						t.Fatalf("seed %d: code = %d body %s, want 200", seed, w.Code, w.Body.String())
					}
					if got.Result != tc.result || !reflect.DeepEqual(got.Undo, tc.undo) {
						t.Fatalf("seed %d: result %q, undo %v, want %q, %v", seed, got.Result, got.Undo, tc.result, tc.undo)
					}
				})
			}
		})
	}
}
