package artifactcache

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// tunnelHosts are the hosts a server's installation needs besides those the cache downloads from.
var tunnelHosts = []string{
	"fill.papermc.io",
	"meta.fabricmc.net",
	"meta.quiltmc.org",
	"api.modrinth.com",
	"files.minecraftforge.net",
	"maven.creeperhost.net", // Forge's installers pick it from Forge's own list of mirrors.
	"launchermeta.mojang.com",
}

const (
	tunnelsPerSource  = 8
	tunnelTimeout     = 30 * time.Minute
	proxyDialTimeout  = 10 * time.Second
	proxyProbeTimeout = 3 * time.Second
)

func tunnelAllowed(target string) bool {
	host, port, err := net.SplitHostPort(target)
	return err == nil && port == "443" && (HostAllowed(host) || slices.Contains(tunnelHosts, strings.ToLower(host)))
}

// serveTunnelState answers 204 while the cache has a proxy that accepts connections.
func (c *Cache) serveTunnelState(w http.ResponseWriter, r *http.Request) {
	if c.Proxy == nil {
		writeErr(w, http.StatusNotFound, "no_proxy", "downloads do not use a proxy")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), proxyProbeTimeout)
	defer cancel()
	conn, err := dialProxy(ctx, c.Proxy)
	if err != nil {
		c.logger().Warn("the download proxy cannot be reached", "err", err)
		writeErr(w, http.StatusBadGateway, "proxy_unreachable", "the download proxy cannot be reached")
		return
	}
	_ = conn.Close()
	w.WriteHeader(http.StatusNoContent)
}

// serveTunnel joins a server's installation to one of the official hosts through the proxy.
func (c *Cache) serveTunnel(w http.ResponseWriter, r *http.Request) {
	if c.Proxy == nil || !tunnelAllowed(r.Host) {
		writeErr(w, http.StatusForbidden, "host_not_allowed", "the cache opens no tunnel to "+r.Host)
		return
	}
	source := "tunnel " + requestSource(r)
	if !c.takeTunnel(source) {
		writeErr(w, http.StatusServiceUnavailable, "busy", "this server has too many open tunnels")
		return
	}
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.releaseSourceLocked(source)
	}()

	upstream, err := dialThrough(r.Context(), c.Proxy, r.Host)
	if err != nil {
		c.logger().Warn("tunnel failed", "host", r.Host, "err", err)
		writeErr(w, http.StatusBadGateway, "upstream_failed", "the download proxy did not connect to "+r.Host)
		return
	}
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	defer client.Close()
	deadline := time.Now().Add(tunnelTimeout)
	_ = client.SetDeadline(deadline)
	_ = upstream.SetDeadline(deadline)
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	ended := make(chan struct{}, 2)
	relay := func(dst io.Writer, src io.Reader) {
		_, _ = io.Copy(dst, src)
		ended <- struct{}{}
	}
	go relay(upstream, buffered)
	go relay(client, upstream)
	<-ended
}

func (c *Cache) takeTunnel(source string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sourceSlots[source] >= tunnelsPerSource {
		return false
	}
	c.sourceSlots[source]++
	return true
}

var defaultProxyPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}

func dialProxy(ctx context.Context, proxy *url.URL) (net.Conn, error) {
	port := proxy.Port()
	if port == "" {
		port = defaultProxyPorts[proxy.Scheme]
	}
	return (&net.Dialer{Timeout: proxyDialTimeout}).DialContext(ctx, "tcp", net.JoinHostPort(proxy.Hostname(), port))
}

// dialThrough opens a connection to the host and port target through proxy.
func dialThrough(ctx context.Context, proxy *url.URL, target string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*proxyDialTimeout)
	defer cancel()
	if strings.HasPrefix(proxy.Scheme, "socks5") {
		dialer, err := xproxy.FromURL(proxy, &net.Dialer{Timeout: proxyDialTimeout})
		if err != nil {
			return nil, err
		}
		return dialer.(xproxy.ContextDialer).DialContext(ctx, "tcp", target)
	}
	conn, err := dialProxy(ctx, proxy)
	if err != nil {
		return nil, err
	}
	if proxy.Scheme == "https" {
		conn = tls.Client(conn, &tls.Config{ServerName: proxy.Hostname()})
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if err := connectThrough(conn, proxy.User, target); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func connectThrough(conn net.Conn, user *url.Userinfo, target string) error {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: http.Header{}}
	if user != nil {
		password, _ := user.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+password)))
	}
	if err := req.Write(conn); err != nil {
		return err
	}
	// The server speaks only after the client's TLS greeting, so the reader holds nothing beyond the answer.
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the proxy answered %s", resp.Status)
	}
	return nil
}
