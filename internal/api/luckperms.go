package api

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/rcon"
)

const (
	lpPageSize = 19
	maxLPPages = 10

	// lpBareReplies end with the same entry before it counts as one without an expiry.
	lpBareReplies = 24
	lpMaxPause    = time.Second
	// lpBusy is LuckPerms' notice that a command waits for an earlier one.
	lpBusy = "Another command is being executed"
	// lpPoll does nothing but carry the text LuckPerms writes while it runs.
	lpPoll = "list"

	// lpGranted and lpDenied stand in for the green and red that are LuckPerms' only sign of a value.
	lpGranted = "\uE000"
	lpDenied  = "\uE001"
)

var (
	errLuckPermsMissing = newError(http.StatusConflict, "luckperms_missing",
		"LuckPerms is not installed on this server, so permission and group changes have no effect; "+
			"the lobby gets it back by re-running the installer, another server needs the LuckPerms plugin added")
	errLuckPermsPlayer = newError(http.StatusNotFound, "luckperms_player_unknown",
		"LuckPerms has no record of this player; players are recorded when they join")
	errLuckPermsGroup = newError(http.StatusNotFound, "luckperms_group_unknown",
		"LuckPerms has no group with this name; create the group first")
)

var (
	unknownCommandRe = regexp.MustCompile(`(?i)^\s*unknown (or incomplete )?command\b`)

	lpValueMarks = strings.NewReplacer("§a", lpGranted, "§c", lpDenied)
	lpHeaderRe   = regexp.MustCompile(`(\S+)'s (\w+):\s+\(page \d+ of (\d+) - (\d+) entries\)`)
	lpEmptyRe    = regexp.MustCompile(`(\S+?)[\x{E000}\x{E001}]? does not have any (permissions set|parents defined)`)
	// lpEntryRe captures the value mark, the node, its contexts and the rest up to the next entry.
	lpEntryRe   = regexp.MustCompile(`>\s*([\x{E000}\x{E001}]?)([^\s>()\x{E000}\x{E001}]+)\s*((?:\([^()=\s]+=[^()]+\)\s*)*)([^>]*)`)
	lpContextRe = regexp.MustCompile(`\(([^()=\s]+)=([^()]+)\)`)
	lpPollRe    = regexp.MustCompile(`There are \d+.* players online.*`)
	// lpLineRe finds where LuckPerms begins a line, because some servers join its lines.
	lpLineRe = regexp.MustCompile(`\[LP\]|> |-\s+expires in`)
	// lpUnlistedRe matches nodes that LuckPerms leaves out of permission info.
	lpUnlistedRe = regexp.MustCompile(`(?i)^(meta|prefix|suffix)\.`)
)

// lpEntry is a permission, or a group written as group.<name>.
type lpEntry struct {
	Node string `json:"node"`
	// Value is nil when the server strips colors from the reply.
	Value *bool  `json:"value,omitempty"`
	World string `json:"world,omitempty"`
	// Contexts lists conditions other than a world, such as server=survival.
	Contexts  string `json:"contexts,omitempty"`
	Temporary bool   `json:"temporary,omitempty"`
}

// plainGroup returns the group of an entry that applies everywhere and without an end.
func (e lpEntry) plainGroup() (string, bool) {
	name, isGroup := strings.CutPrefix(e.Node, lpGroupPrefix)
	granted := e.Value != nil && *e.Value
	return name, isGroup && granted && e.World == "" && e.Contexts == "" && !e.Temporary
}

const lpGroupPrefix = "group."

// lpInfo is a LuckPerms command that lists one kind of entry, and the words its reply is recognized by.
type lpInfo struct {
	command, title, none, nodePrefix string
}

var (
	lpPermissionInfo = lpInfo{command: "permission info", title: "Permissions", none: "permissions set"}
	lpParentInfo     = lpInfo{command: "parent info", title: "Parents", none: "parents defined", nodePrefix: lpGroupPrefix}
)

// lpListing puts a player's list together from answers of which any line can be missing.
type lpListing struct {
	info   lpInfo
	player string

	// open is true while the lines that arrive belong to this list.
	open         bool
	pages, total int
	entries      []lpEntry
	// bare counts how often an entry ended a reply without an expiry since it was last seen with one.
	bare map[string]int
	// ending is the entry that ended a reply last.
	ending string
}

// questions asks for every page in both orders, so that an entry ending one answer has others behind it in the next.
func (l *lpListing) questions() []string {
	var asked []string
	for page := range max(1, min(l.pages, maxLPPages)) {
		question := fmt.Sprintf("lp user %s %s %d", l.player, l.info.command, page+1)
		asked = append(asked, question, question+" !")
	}
	return asked
}

// add takes one RCON reply and reports whether the list is complete.
func (l *lpListing) add(reply string) bool {
	marked := rcon.StripColors(lpValueMarks.Replace(reply))
	for _, m := range lpEmptyRe.FindAllStringSubmatch(marked, -1) {
		if strings.EqualFold(m[1], l.player) && m[2] == l.info.none {
			l.total, l.entries = 0, nil
			return true
		}
	}
	if lines := lpLines(reply); len(lines) > 0 && strings.HasPrefix(lines[0], "-") {
		// The reply begins with an expiry, which may belong to the entry before it.
		delete(l.bare, l.ending)
	}
	headers := lpHeaderRe.FindAllStringSubmatch(marked, -1)
	for i, lines := range lpHeaderRe.Split(marked, -1) {
		if i > 0 {
			l.begin(headers[i-1])
		}
		if l.open && l.addLines(lines, i < len(headers)) {
			return true
		}
	}
	return false
}

func (l *lpListing) begin(header []string) {
	pages, err1 := strconv.Atoi(header[3])
	total, err2 := strconv.Atoi(header[4])
	l.open = errors.Join(err1, err2) == nil && strings.EqualFold(header[1], l.player) && header[2] == l.info.title &&
		pages == (total+lpPageSize-1)/lpPageSize
	if l.open && total != l.total {
		l.pages, l.total, l.entries = pages, total, nil
		clear(l.bare)
	}
}

func (l *lpListing) addLines(lines string, ended bool) bool {
	rows := lpEntryRe.FindAllStringSubmatch(lines, -1)
	for i, row := range rows {
		e, last := l.info.entry(row), i == len(rows)-1 && !ended
		if !l.whole(strings.TrimSpace(row[1]+row[2]+row[3]), e.Temporary, last) {
			continue
		}
		if !slices.ContainsFunc(l.entries, func(have lpEntry) bool { return reflect.DeepEqual(have, e) }) {
			l.entries = append(l.entries, e)
		}
	}
	if len(l.entries) > l.total {
		l.entries = nil
	}
	return l.total > 0 && len(l.entries) >= min(l.total, maxLPPages*lpPageSize)
}

// whole reports whether an entry has arrived with its expiry, a line of its own that the end of a reply may cut off.
func (l *lpListing) whole(entry string, temporary, last bool) bool {
	if temporary {
		delete(l.bare, entry)
	}
	if temporary || !last {
		return true
	}
	l.ending = entry
	l.bare[entry]++
	return l.bare[entry] >= lpBareReplies
}

func (info lpInfo) entry(row []string) lpEntry {
	e := lpEntry{Node: info.nodePrefix + row[2], Temporary: strings.Contains(row[4], "expires in")}
	if row[1] != "" || info.nodePrefix != "" {
		granted := row[1] != lpDenied
		e.Value = &granted
	}
	var others []string
	for _, context := range lpContextRe.FindAllStringSubmatch(row[3], -1) {
		if context[1] == "world" && e.World == "" {
			e.World = context[2]
			continue
		}
		others = append(others, context[1]+"="+context[2])
	}
	e.Contexts = strings.Join(others, ", ")
	return e
}

type lpList struct {
	entries []lpEntry
	// read is false unless every requested entry arrived.
	read bool
	// truncated means that the player has more entries than were read.
	truncated bool
	// lines are LuckPerms' own, each kept once.
	lines []string
}

func (l *lpList) hear(reply string) {
	for _, line := range lpLines(reply) {
		if !slices.Contains(l.lines, line) {
			l.lines = append(l.lines, line)
		}
	}
}

// prior returns the lasting entry a change would replace; known is false when the list does not settle whether there is one.
func (l lpList) prior(node, world string) (entry *lpEntry, known bool) {
	if !l.read || lpUnlistedRe.MatchString(node) {
		return nil, false
	}
	for i := range l.entries {
		e := &l.entries[i]
		if !strings.EqualFold(e.Node, node) {
			continue
		}
		if e.Temporary || e.Contexts != "" {
			return nil, false
		}
		if strings.EqualFold(e.World, world) {
			entry = e
		}
	}
	return entry, entry != nil || !l.truncated
}

// lpSession talks to LuckPerms, which answers on a thread of its own: RCON carries only the lines it writes while a command runs.
type lpSession struct {
	run runCommandFunc
}

// ask repeats questions until answered accepts a reply; try is the number of the question that was answered, or 0.
func (s lpSession) ask(questions func() []string, answered func(reply string) bool) (try int, err error) {
	start, pace := time.Now(), time.Duration(0)
	for sent := 0; time.Since(start) < lpPatience; {
		round, early := time.Now(), false
		for i, question := range questions() {
			sent++
			reply, err := s.run(question)
			if err != nil {
				return 0, err
			}
			if unknownCommandRe.MatchString(rcon.StripColors(reply)) {
				return 0, errLuckPermsMissing
			}
			if answered(reply) {
				return sent, nil
			}
			// LuckPerms queues its commands, so a round that finds it at an earlier one came too soon.
			early = early || i == 0 && lpSays(reply, lpBusy)
		}
		if early {
			pace *= 2
		} else {
			pace = pace * 3 / 4
		}
		pace = max(pace, time.Since(round))
		pause := min(max(pace, time.Since(start)/50), lpMaxPause)
		for asked := time.Now(); time.Since(asked) < pause; {
			reply, err := s.run(lpPoll)
			if err != nil {
				return 0, err
			}
			if answered(reply) {
				return sent, nil
			}
		}
	}
	return 0, nil
}

// read returns the player's groups and permissions in one list.
func (s lpSession) read(player string) (lpList, error) {
	list := lpList{read: true}
	for _, info := range []lpInfo{lpParentInfo, lpPermissionInfo} {
		part, err := s.readInfo(player, info)
		if err != nil {
			return lpList{}, err
		}
		list.entries = append(list.entries, part.entries...)
		list.read = list.read && part.read
		list.truncated = list.truncated || part.truncated
		list.lines = append(list.lines, part.lines...)
	}
	return list, nil
}

func (s lpSession) readInfo(player string, info lpInfo) (lpList, error) {
	var list lpList
	var refused error
	got := lpListing{info: info, player: player, bare: map[string]int{}}
	try, err := s.ask(got.questions, func(reply string) bool {
		list.hear(reply)
		refused = lpRefusal(reply, player, "")
		return refused != nil || got.add(reply)
	})
	if err != nil {
		return lpList{}, err
	}
	if refused != nil {
		return lpList{}, refused
	}
	list.entries, list.read = got.entries, try > 0
	list.truncated = list.read && got.total > len(got.entries)
	slices.SortFunc(list.entries, func(a, b lpEntry) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), strings.Compare(a.World, b.World), strings.Compare(a.Contexts, b.Contexts))
	})
	return list, nil
}

type lpResult string

const (
	lpChanged   lpResult = "changed"
	lpUnchanged lpResult = "unchanged"
	lpUnknown   lpResult = "unknown"
)

// lpChange is a command that is safe to repeat, with the sentences LuckPerms answers it with.
type lpChange struct {
	command, done, nothing string
}

// change also returns the line LuckPerms answered with; settled means that the list already shows the wanted state.
func (s lpSession) change(edit lpEdit, c lpChange, settled bool) (result lpResult, line string, err error) {
	var refused error
	result = lpUnknown
	try, err := s.ask(func() []string { return []string{c.command} }, func(reply string) bool {
		refused = lpRefusal(reply, edit.player, edit.group)
		for _, l := range lpLines(reply) {
			if lpSays(l, c.done) {
				result, line = lpChanged, l
				return true
			}
			if lpSays(l, c.nothing) {
				result, line = lpUnchanged, l
			}
		}
		return refused != nil || line != ""
	})
	if err != nil {
		return lpUnknown, "", err
	}
	if refused != nil {
		return lpUnchanged, "", refused
	}
	// A repeated command finds the change its first try made, unless there was nothing to change.
	if result == lpUnchanged && try > 1 && !settled {
		result = lpChanged
	}
	return result, line, nil
}

func lpSays(reply, sentence string) bool {
	return strings.Contains(strings.ToLower(rcon.StripColors(reply)), strings.ToLower(sentence))
}

func lpRefusal(reply, player, group string) error {
	if lpSays(reply, "a user for "+player+" could not be found") {
		return errLuckPermsPlayer
	}
	if group != "" && lpSays(reply, "a group named "+group+" could not be found") {
		return errLuckPermsGroup
	}
	return nil
}

// lpLines returns LuckPerms' own lines without its notice about queued commands.
func lpLines(reply string) []string {
	var kept []string
	for line := range strings.Lines(lpLineRe.ReplaceAllString(rcon.StripColors(reply), "\n$0")) {
		line = strings.TrimSpace(lpPollRe.ReplaceAllString(line, ""))
		if lpLineRe.MatchString(line) && !strings.Contains(line, lpBusy) {
			kept = append(kept, line)
		}
	}
	return kept
}
