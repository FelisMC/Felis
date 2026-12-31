package api

import (
	"bytes"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"github.com/BurntSushi/toml"
)

const (
	frpConfigFile    = "frpc.toml"
	defaultFrpPort   = 7000
	maxFrpTunnels    = 64
	maxFrpTunnelName = 64
	maxFrpSecret     = 512
	// frpPlayerAddress makes frpc tell the proxy the address a player connects from.
	frpPlayerAddress = "v2"
)

var frpHostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// frpTunnel forwards RemotePort of the frp server to exactly one of the game entry, a port of Server, or a port of Address.
type frpTunnel struct {
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	GameEntry bool   `json:"gameEntry,omitempty"`
	Server    string `json:"server,omitempty"`
	Address   string `json:"address,omitempty"`
	Port      int    `json:"port,omitempty"`
	// RemotePort=0 lets the frp server choose.
	RemotePort int `json:"remotePort"`
}

// frpSettings is the part of frpc.toml the panel edits; everything else in the file is kept.
type frpSettings struct {
	ServerAddr string      `json:"serverAddr"`
	ServerPort int         `json:"serverPort"`
	User       string      `json:"user"`
	TokenSet   bool        `json:"tokenSet"`
	Tunnels    []frpTunnel `json:"tunnels"`
	// OtherProxies names the proxies of the file that are not tunnels in the sense above.
	OtherProxies []string `json:"otherProxies"`
	// Revision is the file's SHA-256, empty while there is none.
	Revision string `json:"revision"`
}

func badFrp(format string, args ...any) error {
	return newError(http.StatusBadRequest, "bad_frp", format, args...)
}

var errFrpUnreadable = newError(http.StatusConflict, "frp_unreadable",
	"frpc.toml is not a TOML file this form can read; correct or delete it under files")

func validPort(port int) bool { return port > 0 && port <= 65535 }

func validFrpText(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

func (t frpTunnel) validate() error {
	switch {
	case strings.TrimSpace(t.Name) == "" || !validFrpText(t.Name, maxFrpTunnelName):
		return badFrp("a tunnel needs a name of at most %d characters", maxFrpTunnelName)
	case t.Protocol != "tcp" && t.Protocol != "udp":
		return badFrp("tunnel %q must be tcp or udp", t.Name)
	case t.RemotePort != 0 && !validPort(t.RemotePort):
		return badFrp("the remote port of tunnel %q must be between 1 and 65535, or 0 to let the frp server choose", t.Name)
	}
	targets := 0
	for _, set := range []bool{t.GameEntry, t.Server != "", t.Address != ""} {
		if set {
			targets++
		}
	}
	switch {
	case targets != 1:
		return badFrp("tunnel %q must lead to one of the game entry, a server or an address", t.Name)
	case t.GameEntry && t.Protocol != "tcp":
		return badFrp("tunnel %q leads to the game entry, which is tcp", t.Name)
	case t.GameEntry && t.Port != 0:
		return badFrp("tunnel %q leads to the game entry, whose port the platform sets", t.Name)
	case !t.GameEntry && !validPort(t.Port):
		return badFrp("the target port of tunnel %q must be between 1 and 65535", t.Name)
	}
	if t.Server != "" {
		if err := naming.ValidateServerName(t.Server); err != nil {
			return badFrp("tunnel %q: invalid server name: %v", t.Name, err)
		}
	}
	if t.Address != "" {
		_, addrErr := netip.ParseAddr(t.Address)
		_, lanErr := v1alpha1.ParseLANPrefix(t.Address)
		if addrErr != nil || lanErr != nil {
			return badFrp("tunnel %q: %q is not an address in a private network", t.Name, t.Address)
		}
	}
	return nil
}

func (s *frpSettings) validate() error {
	host := net.ParseIP(s.ServerAddr) != nil || frpHostRE.MatchString(s.ServerAddr)
	switch {
	case !host:
		return badFrp("give the address of the frp server as a host name or an IP address")
	case !validPort(s.ServerPort):
		return badFrp("the port of the frp server must be between 1 and 65535")
	case !validFrpText(s.User, maxFrpTunnelName):
		return badFrp("the user name has at most %d characters", maxFrpTunnelName)
	case len(s.Tunnels) > maxFrpTunnels:
		return badFrp("a program has at most %d tunnels", maxFrpTunnels)
	}
	names := map[string]bool{}
	for _, t := range s.Tunnels {
		if err := t.validate(); err != nil {
			return err
		}
		if names[t.Name] {
			return badFrp("two tunnels are named %q", t.Name)
		}
		names[t.Name] = true
	}
	return nil
}

// reach is what the tunnels, and an frp server inside a private network, need the program to connect to.
func (s *frpSettings) reach() v1alpha1.ProgramReach {
	var reach v1alpha1.ProgramReach
	if lan, err := v1alpha1.ParseLANPrefix(s.ServerAddr); err == nil {
		reach.CIDRs = append(reach.CIDRs, lan.String())
	}
	for _, t := range s.Tunnels {
		switch {
		case t.GameEntry:
			reach.GameEntry = true
		case t.Server != "":
			reach.Servers = append(reach.Servers, t.Server)
		default:
			reach.CIDRs = append(reach.CIDRs, t.Address)
		}
	}
	return reach
}

// frpConfig is frpc.toml with everything in it.
type frpConfig map[string]any

func parseFrpConfig(content []byte) (frpConfig, error) {
	config := frpConfig{}
	if _, err := toml.Decode(string(content), &config); err != nil {
		return nil, errFrpUnreadable
	}
	return config, nil
}

func (c frpConfig) encode() ([]byte, error) {
	var out bytes.Buffer
	enc := toml.NewEncoder(&out)
	enc.Indent = ""
	if err := enc.Encode(map[string]any(c)); err != nil {
		return nil, fmt.Errorf("encode %s: %w", frpConfigFile, err)
	}
	return out.Bytes(), nil
}

func (c frpConfig) proxies() ([]map[string]any, error) {
	switch raw := c["proxies"].(type) {
	case nil:
		return nil, nil
	case []map[string]any:
		return raw, nil
	case []any:
		out := make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			proxy, ok := item.(map[string]any)
			if !ok {
				return nil, errFrpUnreadable
			}
			out = append(out, proxy)
		}
		return out, nil
	default:
		return nil, errFrpUnreadable
	}
}

// subtable returns a copy of table[key], or a new table.
func subtable(table map[string]any, key string) map[string]any {
	have, _ := table[key].(map[string]any)
	return copyTable(have)
}

func copyTable(table map[string]any) map[string]any {
	out := make(map[string]any, len(table))
	maps.Copy(out, table)
	return out
}

func tomlString(table map[string]any, key string) string {
	s, _ := table[key].(string)
	return s
}

func tomlInt(table map[string]any, key string) int {
	n, _ := table[key].(int64)
	return int(n)
}

// tunnelOf reads a proxy as a tunnel; ok is false for a proxy the panel does not edit.
func tunnelOf(proxy map[string]any, entry string) (t frpTunnel, ok bool) {
	t = frpTunnel{Name: tomlString(proxy, "name"), Protocol: tomlString(proxy, "type"), RemotePort: tomlInt(proxy, "remotePort")}
	host, port := tomlString(proxy, "localIP"), tomlInt(proxy, "localPort")
	switch {
	case entry != "" && net.JoinHostPort(host, strconv.Itoa(port)) == entry:
		t.GameEntry = true
	case net.ParseIP(host) != nil:
		t.Address, t.Port = host, port
	default:
		t.Server, t.Port = host, port
	}
	return t, t.validate() == nil
}

func (c frpConfig) settings(entry, revision string) (*frpSettings, error) {
	proxies, err := c.proxies()
	if err != nil {
		return nil, err
	}
	auth := subtable(c, "auth")
	s := &frpSettings{
		ServerAddr: tomlString(c, "serverAddr"), ServerPort: tomlInt(c, "serverPort"), User: tomlString(c, "user"),
		TokenSet: tomlString(auth, "token") != "",
		Tunnels:  []frpTunnel{}, OtherProxies: []string{}, Revision: revision,
	}
	if s.ServerPort == 0 {
		s.ServerPort = defaultFrpPort
	}
	for _, proxy := range proxies {
		if t, ok := tunnelOf(proxy, entry); ok {
			s.Tunnels = append(s.Tunnels, t)
		} else {
			s.OtherProxies = append(s.OtherProxies, tomlString(proxy, "name"))
		}
	}
	return s, nil
}

// apply writes s into the file and keeps what the panel does not edit; a nil token keeps the stored one.
func (c frpConfig) apply(s *frpSettings, token *string, entry string) error {
	proxies, err := c.proxies()
	if err != nil {
		return err
	}
	c["serverAddr"], c["serverPort"] = s.ServerAddr, s.ServerPort
	setOrDrop(c, "user", s.User)
	if _, set := c["loginFailExit"]; !set {
		c["loginFailExit"] = false
	}
	if token != nil {
		auth := subtable(c, "auth")
		setOrDrop(auth, "token", *token)
		if *token != "" {
			auth["method"] = "token"
		}
		setOrDrop(c, "auth", auth)
	}

	next, known := []map[string]any{}, map[string]map[string]any{}
	for _, proxy := range proxies {
		if _, ok := tunnelOf(proxy, entry); ok {
			known[tomlString(proxy, "name")] = proxy
		} else {
			next = append(next, proxy)
		}
	}
	for _, t := range s.Tunnels {
		if slices.ContainsFunc(next, func(proxy map[string]any) bool { return tomlString(proxy, "name") == t.Name }) {
			return badFrp("frpc.toml already has another proxy or tunnel named %q", t.Name)
		}
		proxy, err := t.proxy(known[t.Name], entry)
		if err != nil {
			return err
		}
		next = append(next, proxy)
	}
	setOrDrop(c, "proxies", next)
	return nil
}

// proxy renders the tunnel over the proxy it replaces, which may be nil.
func (t frpTunnel) proxy(old map[string]any, entry string) (map[string]any, error) {
	before, _ := tunnelOf(old, entry)
	proxy := copyTable(old)
	proxy["name"], proxy["type"] = t.Name, t.Protocol
	setOrDrop(proxy, "remotePort", t.RemotePort)
	transport := subtable(proxy, "transport")
	if before.GameEntry {
		delete(transport, "proxyProtocolVersion")
	}
	switch {
	case t.GameEntry:
		host, port, err := net.SplitHostPort(entry)
		if err != nil {
			return nil, newError(http.StatusConflict, "no_game_entry", "this platform has no game entry a tunnel could lead to")
		}
		number, err := strconv.Atoi(port)
		if err != nil {
			return nil, fmt.Errorf("port of the tunnel entry %q: %w", entry, err)
		}
		proxy["localIP"], proxy["localPort"] = host, number
		transport["proxyProtocolVersion"] = frpPlayerAddress
	case t.Server != "":
		proxy["localIP"], proxy["localPort"] = t.Server, t.Port
	default:
		proxy["localIP"], proxy["localPort"] = t.Address, t.Port
	}
	setOrDrop(proxy, "transport", transport)
	return proxy, nil
}

// setOrDrop removes a key instead of storing an empty value.
func setOrDrop(table map[string]any, key string, value any) {
	empty := false
	switch v := value.(type) {
	case string:
		empty = v == ""
	case int:
		empty = v == 0
	case map[string]any:
		empty = len(v) == 0
	case []map[string]any:
		empty = len(v) == 0
	}
	if empty {
		delete(table, key)
		return
	}
	table[key] = value
}
