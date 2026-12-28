package best.lolicon.felis.velocity;

import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import com.velocitypowered.api.proxy.server.ServerInfo;
import org.slf4j.Logger;

import java.net.InetSocketAddress;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;

// Only full successful refreshes remove registrations; intervening polls may update direct endpoints.
final class ServerRegistry {
    private static final int DEFAULT_PORT = 25565;
    private static final String ENDPOINT_DIRECT = "direct";

    private final ProxyServer proxy;
    private final Logger log;
    private final BackendProtocols protocols;
    private final String rootDomain;

    private final Map<String, ServerView> byName = new ConcurrentHashMap<>();
    private final Map<String, String> subdomainToName = new ConcurrentHashMap<>();

    ServerRegistry(ProxyServer proxy, Logger log, BackendProtocols protocols, String rootDomain) {
        this.proxy = proxy;
        this.log = log;
        this.protocols = protocols;
        this.rootDomain = rootDomain == null ? null : rootDomain.toLowerCase(Locale.ROOT);
    }

    /** refresh reconciles registrations against a freshly fetched server list. */
    void refresh(Collection<ServerView> servers) {
        Set<String> seen = new HashSet<>();
        Map<String, String> subdomains = new HashMap<>();
        for (ServerView v : servers) {
            String name = v.name();
            if (name == null || name.isEmpty()) {
                continue;
            }
            seen.add(name);
            byName.put(name, v);
            String sub = v.subdomain();
            if (sub != null && !sub.isEmpty()) {
                subdomains.put(sub.toLowerCase(Locale.ROOT), name);
            }
            track(v);
        }
        // Iterate a copy, because deregister changes byName.
        for (String name : new ArrayList<>(byName.keySet())) {
            if (!seen.contains(name)) {
                deregister(name);
            }
        }
        // A subdomain no server holds any more stops routing.
        subdomainToName.putAll(subdomains);
        subdomainToName.keySet().retainAll(subdomains.keySet());
    }

    // Poll updates apply only to names known by the last full refresh.
    void observe(ServerView v) {
        String name = v.name();
        if (name == null || byName.computeIfPresent(name, (key, listed) -> v.withListFlags(listed)) == null) {
            return;
        }
        track(v);
    }

    private void track(ServerView v) {
        ensureRegistered(v);
        if (v.ready()) {
            proxy.getServer(v.name()).ifPresent(protocols::learn);
        } else {
            protocols.forget(v.name());
        }
    }

    private void ensureRegistered(ServerView v) {
        String addr = v.endpointAddress();
        if (!ENDPOINT_DIRECT.equalsIgnoreCase(v.endpointMode()) || addr == null || addr.isEmpty()) {
            return; // not up (the address is a fallback server's name) or never started
        }
        InetSocketAddress target = parseAddress(addr);
        Optional<RegisteredServer> existing = proxy.getServer(v.name());
        if (existing.isPresent()) {
            if (existing.get().getServerInfo().getAddress().equals(target)) {
                return; // already registered at this address
            }
            proxy.unregisterServer(existing.get().getServerInfo()); // address changed → re-register
            protocols.forget(v.name());
        }
        proxy.registerServer(new ServerInfo(v.name(), target));
        log.info("Felis: registered backend {} -> {}", v.name(), addr);
    }

    private void deregister(String name) {
        byName.remove(name);
        protocols.forget(name);
        proxy.getServer(name).ifPresent(rs -> {
            proxy.unregisterServer(rs.getServerInfo());
            log.info("Felis: deregistered backend {}", name);
        });
    }

    /** resolveByHost maps {@code subdomain.<root_domain>} to its current view. */
    Optional<ServerView> resolveByHost(String host) {
        if (host == null || rootDomain == null) {
            return Optional.empty();
        }
        String h = host.toLowerCase(Locale.ROOT);
        String suffix = "." + rootDomain;
        if (!h.endsWith(suffix)) {
            return Optional.empty();
        }
        String sub = h.substring(0, h.length() - suffix.length());
        String name = subdomainToName.get(sub);
        return name == null ? Optional.empty() : Optional.ofNullable(byName.get(name));
    }

    /** Returns the server that a connection to this host enters under the policy; host may be null. */
    Optional<ServerView> entryTarget(EntryPolicy policy, String host, String loginServer, String lobbyServer) {
        boolean lobby = !lobbyServer.isEmpty() && policy.useLobby();
        if (lobby && policy.mode() == EntryPolicy.Mode.LOBBY) {
            return Optional.ofNullable(view(lobbyServer));
        }
        if (policy.mode() == EntryPolicy.Mode.DOMAIN) {
            Optional<ServerView> named = resolveByHost(host).filter(v -> !v.name().equalsIgnoreCase(loginServer));
            if (named.isPresent()) {
                return named;
            }
        }
        ServerView target = view(policy.defaultServer());
        return Optional.ofNullable(target != null || !lobby ? target : view(lobbyServer));
    }

    ServerView view(String name) {
        return name == null ? null : byName.get(name);
    }

    /** The server's name as messages show it, or the given name when no server is listed under it. */
    String label(String name) {
        ServerView view = view(name);
        return view == null ? name : view.label();
    }

    boolean isManaged(String name) {
        return name != null && byName.containsKey(name);
    }

    /** dialable is a registered backend whose protocol is known; asking may take a second, so call it off the event threads. */
    Optional<RegisteredServer> dialable(String name) {
        return proxy.getServer(name).filter(protocols::settled);
    }

    Collection<ServerView> all() {
        return new ArrayList<>(byName.values());
    }

    /** parseAddress splits {@code host[:port]} into an unresolved socket address. */
    static InetSocketAddress parseAddress(String addr) {
        int idx = addr.lastIndexOf(':');
        if (idx > 0 && idx < addr.length() - 1) {
            try {
                int port = Integer.parseInt(addr.substring(idx + 1));
                // Unresolved, because Velocity resolves hostnames at connect time.
                return InetSocketAddress.createUnresolved(addr.substring(0, idx), port);
            } catch (NumberFormatException ignored) {
                // not host:port → fall through to the default Minecraft port
            }
        }
        return InetSocketAddress.createUnresolved(addr, DEFAULT_PORT);
    }
}
