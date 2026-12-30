package api

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// accessFile names one of the game's own access list files.
type accessFile string

const (
	whitelistFile accessFile = "whitelist.json"
	banListFile   accessFile = "banned-players.json"
	userCacheFile            = "usercache.json"

	serverPropsFile = "server.properties"
)

// whitelistLine captures the value of white-list in server.properties.
var whitelistLine = regexp.MustCompile(`(?m)^[ \t\f]*white-list(?:[ \t\f]*[=:]|[ \t\f])[ \t\f]*(\S*)`)

// whitelistSetting takes the last line, as the game does, and reports false for found without one.
func whitelistSetting(props []byte) (enabled, found bool) {
	lines := whitelistLine.FindAllSubmatch(props, -1)
	if len(lines) == 0 {
		return false, false
	}
	return strings.EqualFold(string(lines[len(lines)-1][1]), "true"), true
}

// setWhitelist changes the last line, which is the one the game reads, and adds one where there is none.
func setWhitelist(props []byte, enabled bool) []byte {
	value := strconv.FormatBool(enabled)
	lines := whitelistLine.FindAllSubmatchIndex(props, -1)
	if len(lines) == 0 {
		if len(props) > 0 && !bytes.HasSuffix(props, []byte("\n")) {
			props = append(props, '\n')
		}
		return append(props, "white-list="+value+"\n"...)
	}
	last := lines[len(lines)-1]
	return slices.Concat(props[:last[2]], []byte(value), props[last[3]:])
}

// whitelistSaved reports whether the game wrote the switch and still holds every other setting of before.
func whitelistSaved(before, after []byte, enabled bool) bool {
	if on, found := whitelistSetting(after); !found || on != enabled {
		return false
	}
	held := map[string]bool{}
	for line := range strings.Lines(string(after)) {
		held[strings.TrimSpace(line)] = true
	}
	for line := range strings.Lines(string(before)) {
		setting := strings.TrimSpace(line)
		if setting != "" && setting[0] != '#' && !whitelistLine.MatchString(setting) && !held[setting] {
			return false
		}
	}
	return true
}

// mcDateLayout is the timestamp format of usercache.json and banned-players.json.
const mcDateLayout = "2006-01-02 15:04:05 -0700"

// neverExpires is the expiry text of a permanent ban.
const neverExpires = "forever"

var errAccessListInvalid = newError(http.StatusUnprocessableEntity, "access_list_invalid",
	"the list file is not a JSON array of players; repair it in the file editor first")

type listedPlayer struct {
	UUID    string `json:"uuid"`
	Name    string `json:"name"`
	Reason  string `json:"reason,omitempty"`
	Expires string `json:"expires,omitempty"`
	// Identity is set by listed only.
	Identity playerIdentity `json:"identity"`
	// MCUUID is set by identifyOfflinePlayers only.
	MCUUID string `json:"mc_uuid,omitempty"`
}

// playerIdentity is the kind of account behind a listed UUID.
type playerIdentity string

const (
	identityPremium    playerIdentity = "premium"
	identityThirdParty playerIdentity = "third_party"
	identityOffline    playerIdentity = "offline"
)

func identityOf(id uuid.UUID, name string) playerIdentity {
	switch {
	case id.Version() == 4:
		return identityPremium
	case id.String() == offlineUUID(name):
		return identityOffline
	default:
		return identityThirdParty
	}
}

func (p listedPlayer) temporary() bool { return p.Expires != "" && p.Expires != neverExpires }

// accessList keeps every raw entry so a rewrite preserves fields and rows the panel does not show.
type accessList struct {
	raw []json.RawMessage
	// players parallels raw; UUID is empty where an entry has no valid UUID.
	players []listedPlayer
}

func parseAccessList(content []byte) (accessList, error) {
	var l accessList
	if len(bytes.TrimSpace(content)) == 0 {
		return l, nil
	}
	if err := json.Unmarshal(content, &l.raw); err != nil {
		return accessList{}, errAccessListInvalid
	}
	l.players = make([]listedPlayer, len(l.raw))
	for i, raw := range l.raw {
		var p listedPlayer
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		if id, err := uuid.Parse(p.UUID); err == nil {
			p.UUID = id.String()
			l.players[i] = p
		}
	}
	return l, nil
}

func (l accessList) listed() []listedPlayer {
	out := []listedPlayer{}
	for _, p := range l.players {
		id, err := uuid.Parse(p.UUID)
		if err != nil {
			continue
		}
		p.Identity = identityOf(id, p.Name)
		out = append(out, p)
	}
	return out
}

func (l accessList) find(id string) (listedPlayer, bool) {
	for _, p := range l.players {
		if p.UUID == id {
			return p, true
		}
	}
	return listedPlayer{}, false
}

// add reports false when the UUID is already listed; a ban with an end is replaced.
func (l *accessList) add(entry any, p listedPlayer) (bool, error) {
	if old, listed := l.find(p.UUID); listed && !old.temporary() {
		return false, nil
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return false, err
	}
	l.remove(p.UUID)
	l.raw = append(l.raw, raw)
	l.players = append(l.players, p)
	return true, nil
}

// remove drops every entry carrying the UUID and reports the first one.
func (l *accessList) remove(id string) (listedPlayer, bool) {
	var (
		removed listedPlayer
		found   bool
		raw     []json.RawMessage
		players []listedPlayer
	)
	for i, p := range l.players {
		if p.UUID == id {
			if !found {
				removed, found = p, true
			}
			continue
		}
		raw = append(raw, l.raw[i])
		players = append(players, p)
	}
	l.raw, l.players = raw, players
	return removed, found
}

func (l accessList) encode() ([]byte, error) {
	raw := l.raw
	if raw == nil {
		raw = []json.RawMessage{}
	}
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// banEntry follows the vanilla field order so the game reads it as one of its own bans.
type banEntry struct {
	UUID    string `json:"uuid"`
	Name    string `json:"name"`
	Created string `json:"created"`
	Source  string `json:"source"`
	Expires string `json:"expires"`
	Reason  string `json:"reason"`
}

func newBanEntry(p accessPlayer, now time.Time) banEntry {
	return banEntry{
		UUID: p.UUID, Name: p.Name, Created: now.Format(mcDateLayout),
		Source: "Felis", Expires: neverExpires, Reason: "Banned by an operator.",
	}
}

// accessPlayer is a resolved identity: the canonical UUID and the name the proxy forwards.
type accessPlayer struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

type cachedProfile struct {
	Name      string `json:"name"`
	UUID      string `json:"uuid"`
	ExpiresOn string `json:"expiresOn"`
}

// offlineUUID is the version 3 UUID that a game without forwarded identities derives from a name.
func offlineUUID(name string) string {
	id := uuid.UUID(md5.Sum([]byte("OfflinePlayer:" + name)))
	id[6] = id[6]&0x0f | 0x30
	id[8] = id[8]&0x3f | 0x80
	return id.String()
}

// parseUserCache drops rows without a valid UUID; a damaged cache reads as empty.
func parseUserCache(content []byte) []cachedProfile {
	var rows []cachedProfile
	if json.Unmarshal(content, &rows) != nil {
		return nil
	}
	out := make([]cachedProfile, 0, len(rows))
	for _, row := range rows {
		if id, err := uuid.Parse(row.UUID); err == nil {
			row.UUID = id.String()
			out = append(out, row)
		}
	}
	return out
}

// joinedProfile takes the first match because the game writes its cache most recently used first.
func joinedProfile(cache []cachedProfile, name string) (accessPlayer, bool) {
	for _, row := range cache {
		if strings.EqualFold(row.Name, name) && mcNameRe.MatchString(row.Name) {
			return accessPlayer{UUID: row.UUID, Name: row.Name}, true
		}
	}
	return accessPlayer{}, false
}

// commandName returns a name the running game resolves to exactly this UUID through its profile cache.
func commandName(cache []cachedProfile, id string, now time.Time) (string, bool) {
	name := ""
	for _, row := range cache {
		if row.UUID != id {
			continue
		}
		expires, err := time.Parse(mcDateLayout, row.ExpiresOn)
		if err == nil && expires.After(now) && mcNameRe.MatchString(row.Name) {
			name = row.Name
			break
		}
	}
	if name == "" {
		return "", false
	}
	// The game indexes its cache by lowercase name, so any other UUID under this name could win the lookup.
	for _, row := range cache {
		if strings.EqualFold(row.Name, name) && row.UUID != id {
			return "", false
		}
	}
	return name, true
}
