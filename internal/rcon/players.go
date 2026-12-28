package rcon

import (
	"regexp"
	"strconv"
	"strings"
)

// Players is the game's answer to the list command; hidden players count as online.
type Players struct {
	Online int32
	Max    int32
	Names  []string
}

var (
	colorCode = regexp.MustCompile(`(?i)§[0-9a-fk-orx]`)
	// nameTag matches what EssentialsX or a team puts around a name, such as [AFK].
	nameTag  = regexp.MustCompile(`\[[^\]]*\]`)
	nameUUID = regexp.MustCompile(`\s\([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\)`)
	// listReplies are unanchored and capture the online, hidden and maximum counts and the text that follows.
	listReplies = []*regexp.Regexp{
		regexp.MustCompile(`(?s)There are (\d+)() of a max(?:imum)?(?: of)? (\d+) players online(.*)`),
		regexp.MustCompile(`(?s)There are (\d+)(?:/(\d+))? out of (?:a )?maximum (?:of )?(\d+) players online(.*)`),
		regexp.MustCompile(`(?s)There are (\d+)()/(\d+) players online(.*)`),
	}
)

func StripColors(reply string) string {
	return colorCode.ReplaceAllString(reply, "")
}

// ParsePlayers reports false when the reply is in no known list format; Names then holds what looks like names.
func ParsePlayers(reply string) (Players, bool) {
	plain := StripColors(reply)
	unread := Players{Names: listedNames(plain)}
	for _, re := range listReplies {
		m := re.FindStringSubmatch(plain)
		if m == nil {
			continue
		}
		online, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			return unread, false
		}
		if m[2] != "" {
			hidden, err := strconv.ParseInt(m[2], 10, 32)
			if err != nil {
				return unread, false
			}
			online += hidden
		}
		limit, err := strconv.ParseInt(m[3], 10, 32)
		if err != nil {
			return unread, false
		}
		return Players{Online: int32(online), Max: int32(limit), Names: listedNames(m[4])}, true
	}
	return unread, false
}

// ListPlayers fails with an empty reply when list fails, and with the reply to list when the second command does.
func ListPlayers(run func(command string) (string, error)) (players Players, reply string, read bool, err error) {
	if reply, err = run("list"); err != nil {
		return Players{}, "", false, err
	}
	if players, read = ParsePlayers(reply); read {
		return players, reply, true, nil
	}
	// A plugin that replaces list leaves the game's own command under its full name.
	own, err := run("minecraft:list")
	if err != nil {
		return players, reply, false, err
	}
	if listed, ok := ParsePlayers(own); ok {
		return listed, own, true, nil
	}
	return players, reply, false, nil
}

// PlainNames asks for the players' real names, without nicknames or decoration, and returns shown when the game lists fewer.
func PlainNames(run func(command string) (string, error), shown []string) []string {
	reply, err := run("minecraft:list uuids")
	if err != nil {
		return shown
	}
	if listed, ok := ParsePlayers(nameUUID.ReplaceAllString(reply, "")); ok && len(listed.Names) >= len(shown) {
		return listed.Names
	}
	return shown
}

// listedNames reads every line's names after its last colon.
func listedNames(text string) []string {
	names := []string{}
	for line := range strings.Lines(text) {
		line = line[strings.LastIndex(line, ":")+1:]
		for part := range strings.SplitSeq(line, ",") {
			name := strings.TrimSpace(nameTag.ReplaceAllString(part, ""))
			if name != "" && name != "." && !strings.ContainsAny(name, " \t") {
				names = append(names, name)
			}
		}
	}
	return names
}
