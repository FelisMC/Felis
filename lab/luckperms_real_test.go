package api

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/rcon"
)

// TestRealLuckPerms reads and changes the entries of players on a running server at LP_RCON; LP_PLAIN means that the server strips colors.
func TestRealLuckPerms(t *testing.T) {
	conn, err := rcon.Dial(os.Getenv("LP_RCON"), "lab", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	commands := 0
	s := lpSession{run: func(command string) (string, error) {
		commands++
		return conn.Execute(command)
	}}
	value := func(v bool) *bool {
		if os.Getenv("LP_PLAIN") != "" {
			return nil
		}
		return &v
	}
	settle := func(command string) {
		if _, err := conn.Execute(command); err != nil {
			t.Fatal(command, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	settle("lp creategroup staff")
	settle("lp creategroup vip")

	for n, size := range []int{0, 1, 4, 19, 37, 45} {
		player := fmt.Sprintf("4eea3d86-263e-3c61-af11-0ca429d0f5%02d", n)
		want := []string{"group.default"}
		if size > 0 {
			settle("lp user " + player + " parent add staff")
			want = append(want, "group.staff")
			settle("lp user " + player + " permission settemp lab.short true 5h")
			want = append(want, text(lpEntry{Node: "lab.short", Value: value(true), Temporary: true}))
		}
		for i := 1; i < size; i++ {
			e := lpEntry{Node: fmt.Sprintf("lab.n%02d", i), Value: value(i%3 != 0)}
			scope := ""
			if i%5 == 1 {
				e.World, scope = "world_nether", " world=world_nether"
			}
			settle(fmt.Sprintf("lp user %s permission set %s %t%s", player, e.Node, i%3 != 0, scope))
			want = append(want, text(e))
		}
		slices.Sort(want)

		var took []time.Duration
		var asked []int
		wrong := 0
		for range 400 {
			start, before := time.Now(), commands
			list, err := s.read(player)
			if err != nil {
				t.Fatal(err)
			}
			took, asked = append(took, time.Since(start)), append(asked, commands-before)
			var got []string
			for _, e := range list.entries {
				if group, plain := e.plainGroup(); plain {
					got = append(got, "group."+group)
					continue
				}
				got = append(got, text(e))
			}
			slices.Sort(got)
			if !list.read || !slices.Equal(got, want) {
				if wrong == 0 {
					t.Errorf("%d entries: read %t\n got %v\nwant %v", size, list.read, got, want)
				}
				wrong++
			}
			time.Sleep(50 * time.Millisecond)
		}
		slices.Sort(took)
		slices.Sort(asked)
		t.Logf("%d entries: %d of 400 wrong; median %v and %d commands, worst %v and %d commands", size, wrong, took[200], asked[200], took[399], asked[399])
	}

	player := "4eea3d86-263e-3c61-af11-0ca429d0f502"
	change := func(edit lpEdit, err error) lpOutcome {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		edit.player = player
		for i, c := range edit.changes {
			as := strings.NewReplacer("Notch", player)
			edit.changes[i] = lpChange{command: as.Replace(c.command), done: as.Replace(c.done), nothing: as.Replace(c.nothing)}
		}
		out := lpOutcome{result: lpUnchanged}
		start := time.Now()
		if err := s.apply(edit, &out); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s in %v: %s; undo %v", out.result, time.Since(start).Round(time.Millisecond), out.text, out.undo)
		return out
	}
	expect := func(out lpOutcome, result lpResult, undo string) {
		t.Helper()
		if out.result != result || (out.undo == nil) != (undo == "") || out.undo != nil && out.undo.Action != undo {
			t.Errorf("%s, undo %+v; want %s, undo %q", out.result, out.undo, result, undo)
		}
	}
	for range 50 {
		expect(change(permissionRequest{Action: "set", Player: "Notch", Node: "lab.new"}.edit()), lpChanged, "unset")
		expect(change(permissionRequest{Action: "unset", Player: "Notch", Node: "lab.new"}.edit()), lpChanged, map[bool]string{true: "set"}[value(true) != nil])
		expect(change(permissionRequest{Action: "unset", Player: "Notch", Node: "lab.new"}.edit()), lpUnchanged, "")
		expect(change(groupRequest{Action: "add", Player: "Notch", Group: "vip"}.edit()), lpChanged, "remove")
		expect(change(groupRequest{Action: "add", Player: "Notch", Group: "vip"}.edit()), lpUnchanged, "")
		expect(change(groupRequest{Action: "remove", Player: "Notch", Group: "vip"}.edit()), lpChanged, "add")
		expect(change(groupRequest{Action: "remove", Player: "Notch", Group: "vip"}.edit()), lpUnchanged, "")
	}
}

func text(e lpEntry) string {
	value := "unknown"
	if e.Value != nil {
		value = fmt.Sprint(*e.Value)
	}
	return fmt.Sprintf("%s=%s@%s%s temporary=%t", e.Node, value, e.World, e.Contexts, e.Temporary)
}
