package best.lolicon.felis.velocity;

import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.FelisApiClient;
import best.lolicon.felis.link.LinkException;
import best.lolicon.felis.link.MonotonicClock;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.event.EventTask;
import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.connection.DisconnectEvent;
import com.velocitypowered.api.event.player.KickedFromServerEvent;
import com.velocitypowered.api.event.player.PlayerChooseInitialServerEvent;
import com.velocitypowered.api.event.player.ServerConnectedEvent;
import com.velocitypowered.api.event.player.ServerPreConnectEvent;
import com.velocitypowered.api.proxy.ConnectionRequestBuilder;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.TranslatableComponent;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.format.NamedTextColor;
import org.slf4j.Logger;

import java.net.InetSocketAddress;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.function.LongSupplier;

/** Host-based routing and the waiting queue: login unless the player is linked and the backend runs, then the backend, or the lobby while it wakes. */
public final class WaitingRouter {
    private static final long WAIT_TIMEOUT_MILLIS = 120_000L; // renewed by each poll that shows the server coming up or meets an outage
    private static final long MAX_WAIT_MILLIS = 60 * 60_000L; // backstop for a start whose status never moves
    private static final long PROGRESS_NOTICE_MILLIS = 60_000L;
    private static final long WAKE_RETRY_MILLIS = 10_000L;
    private static final String DESIRED_STOPPED = "Stopped";
    private static final String DESIRED_HIBERNATED = "Hibernated";
    private static final long LINK_GRACE_MILLIS = 10 * 60_000L; // a positive link answer may stand in for felis-api this long
    private static final long GATE_NOTICE_INTERVAL_MILLIS = 15_000L; // the gate retries its release; show a denial once per interval
    private static final int TRANSFER_ATTEMPTS = 3; // dials into a server that fails the connect without a reason
    private static final long BOUNCE_MILLIS = 60_000L; // a connection lost this soon after a queued move counts as a failed dial
    private static final long REDIAL_DELAY_MILLIS = 10_000L; // felis-api may still report a server that just crashed as ready
    private static final long MOVE_NOTICE_MILLIS = 10_000L; // warning before a player is taken off the server they play on
    private static final long RETURN_MILLIS = 5 * 60_000L;
    private static final String LOST_CONNECTION_KEY = "velocity.error.internal-server-connection-error";

    private final ProxyServer proxy;
    private final Logger log;
    private final FelisApiClient api;
    private final ServerRegistry registry;
    private final FelisVelocityPlugin plugin;
    private final String loginServer;
    private final String lobbyServer;

    private volatile EntryPolicy entryPolicy = EntryPolicy.legacy(); // stands in until felis-api gives the first one
    private volatile boolean policyRead;
    private final Map<UUID, EntryPolicy> entrySessions = new ConcurrentHashMap<>();
    private final LinkGate links;
    private final Map<UUID, Waiter> waiting = new ConcurrentHashMap<>();
    private final Map<UUID, String> pendingTargets = new ConcurrentHashMap<>();
    private final Map<UUID, Long> lastGateNotice = new ConcurrentHashMap<>();
    private final Set<UUID> authorizing = ConcurrentHashMap.newKeySet(); // login releases and queue entries mid-authorization; drops the gate's repeated sends
    private final Map<UUID, Dial> lastDials = new ConcurrentHashMap<>(); // each player's last move out of the queue
    private final Map<UUID, Waiter> dialWaits = new ConcurrentHashMap<>(); // the wait each player had when their latest dial began
    private final Map<UUID, String> exits = new ConcurrentHashMap<>(); // without a lobby: the one server a released player may leave the login space for
    private final Map<UUID, Return> returns = new ConcurrentHashMap<>(); // where a player asked to reconnect goes next
    private final AtomicBoolean ticking = new AtomicBoolean(false); // overlapping ticks would add load while felis-api is slow

    private volatile MenuTransferListener menuListener; // null until ControlChannel is wired in at init; read on the tick pool
    private volatile LongSupplier clock = MonotonicClock::millis; // tests move it to walk a long start

    WaitingRouter(ProxyServer proxy, Logger log, FelisApiClient api, ServerRegistry registry,
                  FelisVelocityPlugin plugin, String loginServer, String lobbyServer) {
        this.proxy = proxy;
        this.log = log;
        this.api = api;
        this.registry = registry;
        this.plugin = plugin;
        this.loginServer = loginServer;
        this.lobbyServer = lobbyServer;
        this.links = new LinkGate(api::linkStatus, LINK_GRACE_MILLIS, MonotonicClock::millis);
    }

    void setEntryPolicy(EntryPolicy policy) {
        boolean first = !policyRead;
        policyRead = true;
        this.entryPolicy = policy;
        for (Map.Entry<UUID, EntryPolicy> session : entrySessions.entrySet()) {
            if (outdated(session.getValue(), policy) && !waiting.containsKey(session.getKey())) {
                proxy.getPlayer(session.getKey()).filter(this::inLogin).ifPresent(player -> entryDisconnect(player,
                        first ? "Felis 刚刚启动完成，请重新连接。" : "玩家入口设置刚刚更改，请重新连接。",
                        first ? "Felis has just finished starting. Please reconnect."
                              : "The player entry settings have just changed. Please reconnect."));
            }
        }
    }

    // The login space and the lobby follow a new policy at once, so a sign-in begun under the old one can no longer finish.
    private boolean outdated(EntryPolicy session, EntryPolicy current) {
        return session.requireAccountLink()
                && (!current.requireAccountLink() || usesLobby(session) != usesLobby(current));
    }

    private boolean inLogin(Player player) {
        return player.getCurrentServer().map(on -> serverNamed(on.getServer(), loginServer)).orElse(false);
    }

    void setClock(LongSupplier clock) {
        this.clock = clock;
    }

    void pruneLinks() {
        links.prune();
    }

    private EntryPolicy policyFor(UUID id) {
        return entrySessions.getOrDefault(id, entryPolicy);
    }

    // A player without an entry session is held to the account link.
    private boolean linkWaived(UUID id) {
        EntryPolicy session = entrySessions.get(id);
        return session != null && !session.requireAccountLink();
    }

    private boolean usesLobby(EntryPolicy policy) {
        return !lobbyServer.isEmpty() && policy.useLobby();
    }

    private boolean usesLobby(UUID id) {
        return usesLobby(policyFor(id));
    }

    /** Moves the player to the lobby; {@link #onServerPreConnect} authorizes it, so an early release is only denied. */
    void releaseFromLogin(Player player) {
        UUID id = player.getUniqueId();
        if (linkWaived(id)) {
            EntryPolicy current = entryPolicy;
            // The router moves its parked players on itself, but Limbo ends their stay once the policy links accounts and has a lobby.
            if (current.requireAccountLink() && usesLobby(current)) {
                releaseToLobby(player);
            }
            return;
        }
        if (!usesLobby(id)) {
            if (waiting.containsKey(id) || exits.containsKey(id) || !authorizing.add(id)) {
                return; // already leaving, waiting, or being decided: the gate's repeats are dropped
            }
            if (!plugin.async(() -> {
                try {
                    releaseWithoutLobby(player);
                } finally {
                    authorizing.remove(id);
                }
            })) {
                authorizing.remove(id);
            }
            return;
        }
        releaseToLobby(player);
    }

    private void releaseToLobby(Player player) {
        Optional<RegisteredServer> lobby = proxy.getServer(lobbyServer);
        if (lobby.isEmpty()) {
            log.warn("Felis: login release for {} but the lobby '{}' is not registered yet",
                    player.getUniqueId(), lobbyServer);
            return; // the gate retries; the next refresh registers the lobby
        }
        player.createConnectionRequest(lobby.get()).connect().whenComplete((result, err) -> {
            if (err != null) {
                log.warn("Felis: login release for {} failed: {}", player.getUniqueId(), err.toString());
                return;
            }
            if (result != null && !result.isSuccessful()) {
                releaseRefused(player, result);
            }
        });
    }

    /** Drops a refused redirect target (gate retries would hit the same refusal), shows its reason, then releases to the lobby. */
    private void releaseRefused(Player player, ConnectionRequestBuilder.Result result) {
        UUID id = player.getUniqueId();
        RegisteredServer attempted = result.getAttemptedConnection();
        String pending = pendingTargets.get(id);
        if (attempted == null || pending == null || !serverNamed(attempted, pending)
                || !pendingTargets.remove(id, pending)) {
            log.warn("Felis: login release for {} did not land: {}", id, result.getStatus());
            return; // a failed move to the lobby itself: the gate retries
        }
        boolean zh = FelisVelocityPlugin.zh(player);
        String label = registry.label(pending);
        Component line = Component.text(
                zh ? "「" + label + "」拒绝了你的连接，已把你送到大厅。"
                   : "« " + label + " » turned you away, so you're in the lobby instead.",
                NamedTextColor.RED);
        Optional<Component> reason = result.getReasonComponent();
        if (reason.isPresent()) {
            line = line.append(Component.text(zh ? " 原因：" : " Reason: ", NamedTextColor.RED))
                    .append(reason.get());
        }
        player.sendMessage(line);
        log.info("Felis: {} refused {} on the login release ({})", pending, id, result.getStatus());
        releaseFromLogin(player);
    }

    // Without a lobby the router picks the exit itself: the ready target, the fallback, or a wait in the login space.
    private void releaseWithoutLobby(Player player) {
        UUID id = player.getUniqueId();
        if (!mayLeaveLogin(player)) {
            return;
        }
        String targetName = pendingTargets.get(id);
        if (targetName == null) {
            entryDisconnect(player, "登录已完成。此地址没有对应的服务器，请使用服务器的连接地址重新连接。",
                    "Signed in. This address leads to no server; reconnect using the server's own address.");
            return;
        }
        ServerView target;
        try {
            target = api.serverStatus(targetName);
        } catch (LinkException e) {
            if (e.statusCode() == 404) {
                pendingTargets.remove(id, targetName);
                String label = registry.label(targetName);
                entryDisconnect(player, "「" + label + "」已不可用。", "« " + label + " » is no longer available.");
            } else {
                log.warn("Felis: login release for {} could not read {}: {}", id, targetName, e.getMessage());
                String outage = outageText(FelisVelocityPlugin.zh(player), registry.label(targetName));
                gateNotice(player, Component.text(outage, NamedTextColor.GRAY));
            }
            return; // an outage leaves the gate asking again
        }
        registry.observe(target);
        Optional<RegisteredServer> backend = joinable(target);
        if (backend.isPresent()) {
            transfer(player, targetName, backend.get(), false, 1);
            return;
        }
        boolean wake = target.ready() || wakesOffline(player, policyFor(id), fallback -> {
            pendingTargets.remove(id);
            transfer(player, fallback.getServerInfo().getName(), fallback, false, 1);
        });
        if (!wake) {
            return;
        }
        pendingTargets.remove(id, targetName);
        wakeAndWaitLinked(player, targetName, false).ifPresent(player::disconnect);
    }

    // Applies the policy for a target that is down: true to wake it, false once the player was sent on or disconnected.
    private boolean wakesOffline(Player player, EntryPolicy policy, Consumer<RegisteredServer> toFallback) {
        return switch (policy.offlineAction()) {
            case WAKE -> true;
            case FALLBACK -> {
                fallback(policy).ifPresentOrElse(toFallback, () -> entryDisconnect(player,
                        "备用服务器不可用，请稍后重连。", "The fallback server is unavailable. Reconnect later."));
                yield false;
            }
            case DISCONNECT -> {
                entryDisconnect(player, "目标服务器当前未运行，请稍后重连。", "The destination is offline. Reconnect later.");
                yield false;
            }
        };
    }

    private Optional<RegisteredServer> fallback(EntryPolicy policy) {
        try {
            ServerView status = api.serverStatus(policy.fallbackServer());
            registry.observe(status);
            return joinable(status);
        } catch (LinkException e) {
            log.warn("Felis: fallback lookup failed: {}", e.getMessage());
            return Optional.empty();
        }
    }

    private Optional<RegisteredServer> joinable(ServerView server) {
        return server.ready() ? registry.dialable(server.name()) : Optional.empty();
    }

    // Re-checks the link before the login gate lets a player go, and tells a player it keeps why.
    private boolean mayLeaveLogin(Player player) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        try {
            if (linked(id)) {
                return true;
            }
            gateNotice(player, Component.text(
                    zh ? "请先完成登录，再离开登录区。"
                       : "Finish signing in before leaving the login area.", NamedTextColor.YELLOW));
        } catch (LinkException e) {
            log.warn("Felis: could not verify login release for {} (status={}): {}",
                    id, e.statusCode(), e.getMessage());
            gateNotice(player, Component.text(
                    zh ? "登录验证暂时不可用，请稍后重试。"
                       : "Login verification is temporarily unavailable. Please wait and try again.",
                    NamedTextColor.RED));
        }
        return false;
    }

    private boolean linked(UUID id) throws LinkException {
        if (linkWaived(id)) {
            return !api.isBlacklisted(id);
        }
        LinkGate.Result r = links.check(id);
        if (r.degraded) {
            log.warn("Felis: felis-api unreachable; admitting {} on a link confirmation from the last {} min",
                    id, LINK_GRACE_MILLIS / 60_000L);
        }
        return r.linked;
    }

    void setMenuTransferListener(MenuTransferListener listener) {
        this.menuListener = listener;
    }

    /** Moves a player already on the proxy to the server picked in the lobby menu; fires {@link MenuTransferListener} on transfer. */
    void enqueueFromMenu(Player player, String serverName) {
        authorizeAndWait(player, serverName, true);
    }

    /** Like {@link #enqueueFromMenu} for /felis go and accepted invites: no menu notification; a wake stays policy-gated on the verified UUID. */
    void enqueueFromCommand(Player player, String serverName) {
        authorizeAndWait(player, serverName, false);
    }

    /** Moves a player past the login gate back to the lobby; nothing to wake, and a wait already joined stays. */
    void toLobby(Player player) {
        boolean zh = FelisVelocityPlugin.zh(player);
        if (!usesLobby(entryPolicy)) {
            player.sendMessage(Component.text(
                    zh ? "此平台没有大厅。" : "This platform has no lobby.", NamedTextColor.YELLOW));
            return;
        }
        if (player.getCurrentServer()
                .map(sc -> serverNamed(sc.getServer(), lobbyServer))
                .orElse(false)) {
            player.sendMessage(Component.text(
                    zh ? "你已经在大厅了。" : "You're already in the lobby.", NamedTextColor.YELLOW));
            return;
        }
        Optional<RegisteredServer> lobby = proxy.getServer(lobbyServer);
        if (lobby.isEmpty()) {
            log.warn("Felis: {} asked for the lobby but '{}' is not registered", player.getUniqueId(), lobbyServer);
            player.sendMessage(Component.text(
                    zh ? "大厅暂时不可用，请稍后再试。" : "The lobby is unavailable right now. Try again shortly.",
                    NamedTextColor.RED));
            return;
        }
        // single dial: the lobby is not a queue target
        transfer(player, lobbyServer, lobby.get(), false, TRANSFER_ATTEMPTS);
    }

    @Subscribe
    public EventTask onChooseInitialServer(PlayerChooseInitialServerEvent event) {
        Player player = event.getPlayer();
        UUID id = player.getUniqueId();
        forget(id);
        EntryPolicy policy = entryPolicy;
        if (!policy.requireAccountLink()) {
            return EventTask.async(() -> chooseAuthenticated(event, policy));
        }
        entrySessions.put(id, policy);
        Optional<ServerView> targetOpt = policyTarget(player, policy);
        if (targetOpt.isEmpty()) {
            return null; // unknown host also falls through to login
        }
        ServerView target = targetOpt.get();
        Optional<RegisteredServer> login = login();
        if (login.isEmpty()) {
            event.setInitialServer(null);
            entryDisconnect(player, "Felis 登录网关不可用，请稍后重连。",
                    "The Felis login gate is unavailable. Please reconnect shortly.");
            return null;
        }
        event.setInitialServer(login.get());
        // login is the gate, not a destination: remembering it would loop the lobby release back into login
        if (target.name().equalsIgnoreCase(loginServer)) {
            return null;
        }
        pendingTargets.put(id, target.name());
        return EventTask.async(() -> skipLogin(event, target.name()));
    }

    // Sends a linked player straight to a running target; anyone felis-api does not confirm stays with the login space.
    private void skipLogin(PlayerChooseInitialServerEvent event, String targetName) {
        UUID id = event.getPlayer().getUniqueId();
        try {
            ServerView target = api.serverStatus(targetName);
            registry.observe(target);
            Optional<RegisteredServer> backend = joinable(target);
            if (backend.isEmpty() || api.isBlacklisted(id) || !linked(id)) {
                return;
            }
            pendingTargets.remove(id, targetName);
            event.setInitialServer(backend.get());
        } catch (LinkException e) {
            log.warn("Felis: {} starts in the login space because {} or the account link could not be checked (status={}): {}",
                    id, targetName, e.statusCode(), e.getMessage());
        }
    }

    private Optional<ServerView> policyTarget(Player player, EntryPolicy policy) {
        Return back = returns.remove(player.getUniqueId());
        Optional<String> host = virtualHost(player);
        boolean returning = back != null && clock.getAsLong() < back.untilMillis()
                && (back.host().equals(host) || !namesAnotherServer(host, back.serverName()));
        ServerView left = returning ? registry.view(back.serverName()) : null;
        return left != null ? Optional.of(left)
                : registry.entryTarget(policy, host.orElse(null), loginServer, lobbyServer);
    }

    private boolean namesAnotherServer(Optional<String> host, String serverName) {
        return host.flatMap(registry::resolveByHost).filter(named -> !named.name().equalsIgnoreCase(serverName)).isPresent();
    }

    /** Has a player connect again to enter the server, because Forge up to 1.20.1 compares mods only while a client connects. */
    void reconnect(Player player, String serverName) {
        long now = clock.getAsLong();
        returns.values().removeIf(back -> now >= back.untilMillis());
        returns.put(player.getUniqueId(), new Return(serverName, virtualHost(player), now + RETURN_MILLIS));
        String label = registry.label(serverName);
        log.info("Felis: {} has to reconnect to enter {}, whose mods are compared while a client connects",
                player.getUniqueId(), serverName);
        player.disconnect(FelisVelocityPlugin.localized(player, zh -> Component.text(
                zh ? "「" + label + "」已就绪，请重新连接，即可直接进入。该服务器的模组只在客户端连接时进行核对。"
                   : "« " + label + " » is ready. Reconnect to enter it directly: its mods are compared only while a client connects.",
                NamedTextColor.YELLOW)));
    }

    private void chooseAuthenticated(PlayerChooseInitialServerEvent event, EntryPolicy policy) {
        Player player = event.getPlayer();
        event.setInitialServer(null);
        try {
            if (api.isBlacklisted(player.getUniqueId())) {
                entryDisconnect(player, "此游戏身份已被禁止登录。", "This game identity is barred.");
                return;
            }
            entrySessions.put(player.getUniqueId(), policy);
            ServerView target = policyTarget(player, policy).orElse(null);
            if (target == null) {
                entryDisconnect(player, "这个地址没有对应的服务器。请向服主索取服务器自己的连接地址。平台所有者可以在「平台设置 → 玩家进入」中指定默认目标。",
                        "This address leads to no server. Ask the server's owner for its own address."
                                + " The platform owner can set a default destination under Platform settings → Player entry.");
                return;
            }
            // Refresh readiness instead of routing on the registration cache alone.
            target = api.serverStatus(target.name());
            registry.observe(target);
            Optional<RegisteredServer> backend = joinable(target);
            if (backend.isPresent()) {
                event.setInitialServer(backend.get());
                return;
            }
            boolean wake = target.ready() || wakesOffline(player, policy, event::setInitialServer);
            if (!wake) {
                return;
            }
            boolean waitInLobby = usesLobby(policy) && policy.waitingSpace() == EntryPolicy.WaitingSpace.LOBBY
                    && !target.name().equalsIgnoreCase(lobbyServer);
            String space = waitInLobby ? lobbyServer : loginServer;
            ServerView spaceStatus = api.serverStatus(space);
            registry.observe(spaceStatus);
            Optional<RegisteredServer> waitingSpace = proxy.getServer(space);
            if (!spaceStatus.ready() || waitingSpace.isEmpty()) {
                noWaitingSpace(player, DESIRED_STOPPED.equalsIgnoreCase(spaceStatus.desiredState()));
                return;
            }
            wakeAndWaitLinked(player, target.name(), false)
                    .ifPresentOrElse(player::disconnect, () -> event.setInitialServer(waitingSpace.get()));
        } catch (LinkException error) {
            log.warn("Felis: entry routing failed for {}: {}", player.getUniqueId(), error.getMessage());
            entryDisconnect(player, "身份或路由服务暂不可用，请稍后重连。", "Identity or routing service is unavailable. Reconnect later.");
        }
    }

    private static void noWaitingSpace(Player player, boolean stopped) {
        if (stopped) {
            entryDisconnect(player, "等待空间不可用，请联系管理员。", "The waiting space is unavailable. Contact the administrator.");
            return;
        }
        entryDisconnect(player, "等待空间正在启动，请约一分钟后重新连接。持续出现时请联系管理员。",
                "The waiting space is starting. Reconnect in about a minute. If this continues, contact the administrator.");
    }

    private static void entryDisconnect(Player player, String zh, String en) {
        player.disconnect(FelisVelocityPlugin.localized(player, chinese -> Component.text(chinese ? zh : en, NamedTextColor.RED)));
    }

    // Recheck linking at the proxy boundary before honoring login's release request.
    @Subscribe
    public EventTask onServerPreConnect(ServerPreConnectEvent event) {
        UUID id = event.getPlayer().getUniqueId();
        dialWaits.compute(id, (key, earlier) -> waiting.get(key)); // no wait clears the entry
        if (linkWaived(id)) {
            return null;
        }
        RegisteredServer previous = event.getPreviousServer();
        if (previous == null || !serverNamed(previous, loginServer)) {
            return null;
        }

        Player player = event.getPlayer();
        event.setResult(ServerPreConnectEvent.ServerResult.denied());
        if (!usesLobby(player.getUniqueId())) {
            String exit = exits.get(player.getUniqueId());
            if (exit != null && serverNamed(event.getOriginalServer(), exit)) {
                event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
                return null;
            }
            player.sendMessage(Component.text(
                    FelisVelocityPlugin.zh(player)
                            ? "登录网关只能把玩家放行到其目标服务器。"
                            : "The login gate may only release players to their own server.",
                    NamedTextColor.RED));
            log.warn("Felis: denied login-gate transfer for {} to {}",
                    player.getUniqueId(), event.getOriginalServer().getServerInfo().getName());
            return null;
        }
        if (!serverNamed(event.getOriginalServer(), lobbyServer)) {
            player.sendMessage(Component.text(
                    FelisVelocityPlugin.zh(player)
                            ? "登录网关只能把玩家放行到大厅。"
                            : "The login gate may only release players to the lobby.",
                    NamedTextColor.RED));
            log.warn("Felis: denied login-gate transfer for {} to {}",
                    player.getUniqueId(), event.getOriginalServer().getServerInfo().getName());
            return null;
        }

        if (!authorizing.add(id)) {
            return null; // the release already being authorized answers; the gate asks again after
        }
        return EventTask.async(() -> {
            try {
                authorizeLoginRelease(event);
            } finally {
                authorizing.remove(id);
            }
        });
    }

    private void authorizeLoginRelease(ServerPreConnectEvent event) {
        Player player = event.getPlayer();
        UUID id = player.getUniqueId();
        if (!mayLeaveLogin(player)) {
            return;
        }

        String targetName = pendingTargets.get(id);
        if (targetName == null
                || targetName.equalsIgnoreCase(loginServer)
                || targetName.equalsIgnoreCase(lobbyServer)) {
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
            pendingTargets.remove(id);
            return;
        }

        Optional<ServerView> known = Optional.ofNullable(registry.view(targetName)).flatMap(this::refreshed);
        if (known.isEmpty()) {
            pendingTargets.remove(id, targetName);
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
            String label = registry.label(targetName);
            player.sendMessage(Component.text(
                    FelisVelocityPlugin.zh(player) ? "「" + label + "」已不可用。"
                       : "« " + label + " » is no longer available.", NamedTextColor.YELLOW));
            return;
        }
        ServerView target = known.get();
        Optional<RegisteredServer> backend = joinable(target);
        if (backend.isPresent()) {
            // pendingTargets stays until ServerConnectedEvent confirms the move, because Limbo and this router retry a failed connect.
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(backend.get()));
            return;
        }

        boolean wake = target.ready() || wakesOffline(player, policyFor(id), fallback -> {
            pendingTargets.remove(id);
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(fallback));
        });
        if (!wake) {
            return;
        }
        pendingTargets.remove(id, targetName);
        event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
        wakeAndWaitLinked(player, targetName, false).ifPresent(refusal -> player.sendMessage(refusal));
    }

    // The listed state may be one refresh old, so it only stands in while felis-api gives no answer.
    private Optional<ServerView> refreshed(ServerView listed) {
        try {
            ServerView status = api.serverStatus(listed.name());
            registry.observe(status);
            return Optional.of(status);
        } catch (LinkException e) {
            return e.statusCode() == 404 ? Optional.empty() : Optional.of(listed);
        }
    }

    @Subscribe
    public void onDisconnect(DisconnectEvent event) {
        if (!replaced(proxy, event.getPlayer())) {
            forget(event.getPlayer().getUniqueId());
        }
    }

    // A refused second login of the same account fires DisconnectEvent too, while the first session plays on.
    static boolean replaced(ProxyServer proxy, Player gone) {
        return proxy.getPlayer(gone.getUniqueId()).filter(live -> live != gone).isPresent();
    }

    private void forget(UUID id) {
        exits.remove(id);
        dialWaits.remove(id);
        lastDials.remove(id);
        pendingTargets.remove(id);
        entrySessions.remove(id);
        waiting.remove(id);
        lastGateNotice.remove(id);
    }

    boolean isWaiting(UUID id) {
        return waiting.containsKey(id);
    }

    @Subscribe
    public EventTask onKickedFromServer(KickedFromServerEvent event) {
        String name = event.getServer().getServerInfo().getName();
        if (event.kickedDuringServerConnect() || name.equalsIgnoreCase(loginServer)) {
            return null;
        }
        return EventTask.async(() -> afterKick(event, name));
    }

    private void afterKick(KickedFromServerEvent event, String name) {
        Player player = event.getPlayer();
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        String label = registry.label(name);
        Optional<Component> reason = event.getServerKickReason().filter(text -> !lostConnection(text));
        Optional<ServerView> status = poll(name).status();
        boolean stopped = status.filter(s -> DESIRED_STOPPED.equalsIgnoreCase(s.desiredState()) || s.startGaveUp()).isPresent();
        boolean comingBack = !stopped && status.filter(s -> reason.isEmpty() || !s.ready()).isPresent();
        EntryPolicy policy = policyFor(id);
        boolean lobbySession = usesLobby(policy) && !name.equalsIgnoreCase(lobbyServer);
        Optional<RegisteredServer> lobby = lobbySession ? proxy.getServer(lobbyServer) : Optional.empty();
        // The login gate releases a linked lobby session only into the lobby, so that session waits there.
        boolean waitInLobby = lobbySession && (policy.requireAccountLink() || policy.waitingSpace() == EntryPolicy.WaitingSpace.LOBBY);
        Optional<RegisteredServer> space = waitInLobby ? lobby : login();
        Waiter other = waiting.get(id);
        // A stopped lobby would keep that session in the login space for good.
        boolean stranded = stopped && usesLobby(policy) && !lobbySession && policy.requireAccountLink();
        if (other != null && !other.serverName.equalsIgnoreCase(name) && space.isPresent() && !stranded) {
            String awaited = registry.label(other.serverName);
            String stillWaiting = zh ? "，你仍在排队等待「" + awaited + "」，就绪后会自动把你传送过去。"
                    : "; you're still waiting for « " + awaited + " » and will be moved in when it's ready.";
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(space.get(),
                    kickLine(zh, label, stopped, stillWaiting, reason)));
            return;
        }
        int failedDials = failedDials(id, name);
        if (comingBack && policy.offlineAction() == EntryPolicy.OfflineAction.WAKE && space.isPresent()
                && failedDials < TRANSFER_ATTEMPTS) {
            long now = clock.getAsLong();
            Waiter waiter = new Waiter(name, now, false, failedDials);
            waiter.nextDialMillis = now + REDIAL_DELAY_MILLIS;
            queue(player, waiter);
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(space.get(), Component.text(
                    zh ? "与「" + label + "」的连接中断了，它恢复后会自动把你送回去。"
                       : "Lost the connection to « " + label + " »; you'll be moved back in once it's up again.",
                    NamedTextColor.YELLOW)));
            return;
        }
        Optional<RegisteredServer> fallback = comingBack && policy.offlineAction() == EntryPolicy.OfflineAction.FALLBACK
                ? fallback(policy)
                : Optional.empty();
        if (fallback.isPresent()) {
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(fallback.get(), Component.text(
                    zh ? "「" + label + "」暂时不可用，已把你送到备用服务器。"
                       : "« " + label + " » is unavailable for now, so you're on the fallback server.",
                    NamedTextColor.YELLOW)));
            return;
        }
        if (lobby.isPresent()) {
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(lobby.get(),
                    kickLine(zh, label, stopped, zh ? "，已把你送回大厅。" : "; you're back in the lobby.", reason)));
            return;
        }
        event.setResult(KickedFromServerEvent.DisconnectPlayer.create(kickLine(zh, label, stopped, zh ? "。" : ".", reason)));
    }

    private static Component kickLine(boolean zh, String label, boolean stopped, String outcome, Optional<Component> reason) {
        String what = zh ? "「" + label + (stopped ? "」已停止运行" : "」断开了你的连接")
                : "« " + label + (stopped ? " » has stopped" : " » disconnected you");
        Component line = Component.text(what + outcome, NamedTextColor.RED);
        if (stopped || reason.isEmpty()) {
            return line;
        }
        return line.append(Component.text(zh ? " 原因：" : " Reason: ", NamedTextColor.RED)).append(reason.get());
    }

    // Velocity supplies this text itself when a backend closes the connection without a kick message.
    private static boolean lostConnection(Component reason) {
        return reason instanceof TranslatableComponent text && LOST_CONNECTION_KEY.equals(text.key());
    }

    // A call that outlived its connection leaves the player's next connection alone.
    private void queue(Player player, Waiter waiter) {
        UUID id = player.getUniqueId();
        if (replaced(proxy, player)) {
            return;
        }
        waiting.put(id, waiter);
        if (replaced(proxy, player)) {
            waiting.remove(id, waiter);
        }
    }

    // A server that drops everyone right after the join would otherwise be dialled forever.
    private int failedDials(UUID id, String serverName) {
        Dial last = lastDials.get(id);
        boolean bounced = last != null && last.serverName().equalsIgnoreCase(serverName)
                && clock.getAsLong() - last.atMillis() <= BOUNCE_MILLIS;
        return bounced ? last.attempt() : 0;
    }

    // gateNotice suppresses the repeats the gate's retry loop would otherwise print every few seconds.
    private void gateNotice(Player player, Component line) {
        long now = clock.getAsLong();
        Long last = lastGateNotice.get(player.getUniqueId());
        if (last != null && now - last < GATE_NOTICE_INTERVAL_MILLIS) {
            return;
        }
        lastGateNotice.put(player.getUniqueId(), now);
        player.sendMessage(line);
    }

    @Subscribe
    public void onServerConnected(ServerConnectedEvent event) {
        String name = event.getServer().getServerInfo().getName();
        UUID id = event.getPlayer().getUniqueId();
        pendingTargets.remove(id, name);
        exits.remove(id, name);
        Waiter waiter = waiting.get(id);
        if (linkWaived(id) && waiter != null && event.getPreviousServer().isEmpty()) {
            String label = registry.label(waiter.serverName);
            event.getPlayer().sendMessage(FelisVelocityPlugin.localized(event.getPlayer(), zh -> Component.text(
                    zh ? "正在等待「" + label + "」启动。服务器就绪后将自动连接。"
                       : "Waiting for « " + label + " » to start. Connection proceeds automatically when ready.",
                    NamedTextColor.GRAY)));
        }
        waiting.computeIfPresent(id, (key, w) -> w.serverName.equalsIgnoreCase(name) ? null : w);
        if (!registry.isManaged(name)
                || name.equalsIgnoreCase(loginServer)
                || name.equalsIgnoreCase(lobbyServer)) {
            return; // system/static servers do not affect user-server activity
        }
        Waiter atDial = dialWaits.remove(id);
        // Keeps only a wait that began during this dial.
        waiting.computeIfPresent(id, (key, w) -> w == atDial ? null : w);
        boolean taken = plugin.async(() -> {
            try {
                api.reportJoin(name, id);
            } catch (LinkException e) {
                // A lost join event hides real activity from the reaper and skips the allowlist entry, so it is logged for the operator.
                plugin.stats().count(ProxyStats.Event.JOIN_EVENT_FAILED);
                log.warn("Felis: join-event for {} on {} failed (status={}): {}",
                        id, name, e.statusCode(), e.getMessage());
            }
        });
        if (!taken) {
            plugin.stats().count(ProxyStats.Event.JOIN_EVENT_DROPPED);
            log.warn("Felis: join-event for {} on {} dropped: the felis-api call queue is full", id, name);
        }
    }

    /** waitingCount is how many players are parked for a backend right now. */
    int waitingCount() {
        return waiting.size();
    }

    /** tick drains the waiting queue; the plugin schedules it on the async pool. */
    void tick() {
        if (waiting.isEmpty() || !ticking.compareAndSet(false, true)) {
            return;
        }
        try {
            drain();
        } finally {
            ticking.set(false);
        }
    }

    private void drain() {
        long now = clock.getAsLong();
        Map<String, Poll> polled = new HashMap<>(); // one status poll per distinct server
        Map<String, Optional<RegisteredServer>> backends = new HashMap<>();
        for (Map.Entry<UUID, Waiter> e : new ArrayList<>(waiting.entrySet())) {
            UUID id = e.getKey();
            Waiter w = e.getValue();
            Optional<Player> player = proxy.getPlayer(id);
            if (player.isEmpty()) {
                waiting.remove(id); // player left the proxy
                continue;
            }
            if (player.get().getCurrentServer().isEmpty()) {
                continue; // between two servers, where a dial would break the move under way
            }
            Poll poll = polled.computeIfAbsent(w.serverName, this::poll);
            if (poll.status().filter(ServerView::ready).isPresent()) {
                moveIn(player.get(), w, backends.computeIfAbsent(w.serverName, registry::dialable), now);
            } else {
                keepWaiting(player.get(), w, poll, now);
            }
        }
    }

    // Removing by waiter leaves a wait the player has meanwhile started for another server.
    private void keepWaiting(Player player, Waiter w, Poll poll, long now) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        ServerView status = poll.status().orElse(null);
        w.moveAnnounced = false;
        if (poll.outage()) {
            w.deadlineMillis = now + WAIT_TIMEOUT_MILLIS;
        }
        if (status != null && !stillComing(player, zh, w, status, now)) {
            waiting.remove(id, w);
        } else if (now > w.deadlineMillis || w.expired(now)) {
            waiting.remove(id, w);
            endWait(player, startTooSlow(player, w.serverName));
        } else if (poll.outage()) {
            outageNotice(player, zh, w, now);
        }
    }

    private Component startTooSlow(Player player, String serverName) {
        boolean zh = FelisVelocityPlugin.zh(player);
        String label = registry.label(serverName);
        if (usesLobby(player.getUniqueId())) {
            return Component.text(
                    zh ? "「" + label + "」启动耗时超出预期。你可以稍后在大厅重试。"
                       : "« " + label + " » is taking longer than expected to start. You can try again from the lobby later.",
                    NamedTextColor.YELLOW);
        }
        return Component.text(
                zh ? "「" + label + "」启动耗时超出预期，请稍后重新连接。"
                   : "« " + label + " » is taking longer than expected to start. Reconnect later.",
                NamedTextColor.YELLOW);
    }

    private void moveIn(Player player, Waiter w, Optional<RegisteredServer> backend, long now) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        String label = registry.label(w.serverName);
        if (w.expired(now)) {
            waiting.remove(id, w);
            endWait(player, Component.text(zh ? "等待「" + label + "」超时。"
                    : "Timed out waiting for « " + label + " ».", NamedTextColor.RED));
            return;
        }
        if (backend.isEmpty()) {
            return; // ready, but its address or protocol is still unknown → next tick
        }
        if (now < w.nextDialMillis || awaitsLobbyRelease(player, w)) {
            return;
        }
        if (!w.moveAnnounced && w.attempts == 0 && playing(player)) {
            w.moveAnnounced = true;
            w.nextDialMillis = now + MOVE_NOTICE_MILLIS;
            player.sendMessage(Component.text(
                    (zh ? "「" + label + "」已就绪，" + MOVE_NOTICE_MILLIS / 1000 + " 秒后把你传送过去。"
                        : "« " + label + " » is ready. You'll be moved in " + MOVE_NOTICE_MILLIS / 1000 + " seconds.")
                            + stayHint(player, zh), NamedTextColor.GREEN));
            return;
        }
        boolean linked;
        try {
            linked = linked(id);
        } catch (LinkException e) {
            if (!w.checkFailed) {
                w.checkFailed = true;
                log.warn("Felis: {} stays queued for {}: the identity check failed (status={}): {}",
                        id, w.serverName, e.statusCode(), e.getMessage());
            }
            outageNotice(player, zh, w, now);
            return; // a later tick asks again
        }
        if (!waiting.remove(id, w)) {
            return; // queued for another server meanwhile
        }
        if (!linked) {
            dropUnlinked(player);
            return;
        }
        player.sendMessage(Component.text(
                zh ? "「" + label + "」已就绪——正在把你传送过去……"
                   : "« " + label + " » is ready — moving you in…", NamedTextColor.GREEN));
        // Tell a menu-driven lobby its tile is live before the player is pulled off it; the proxy still performs the actual Connect just below.
        MenuTransferListener listener = menuListener;
        if (w.fromMenu && listener != null) {
            listener.onReady(player, w.serverName);
        }
        lastDials.put(id, new Dial(w.serverName, w.attempts + 1, now));
        transfer(player, w.serverName, backend.get(), w.fromMenu, w.attempts + 1);
    }

    // The login space and the lobby are where players wait; anywhere else they are in a game.
    private boolean playing(Player player) {
        return player.getCurrentServer()
                .filter(on -> !serverNamed(on.getServer(), loginServer) && !serverNamed(on.getServer(), lobbyServer))
                .isPresent();
    }

    // Empty unless /felis go knows the server the player is on.
    private String stayHint(Player player, boolean zh) {
        String here = player.getCurrentServer().map(on -> on.getServerInfo().getName()).orElse(null);
        if (!playing(player) || !registry.isManaged(here)) {
            return "";
        }
        return zh ? "想留在这里，请执行 /felis go " + here + "。" : " To stay here instead, run /felis go " + here + ".";
    }

    // onServerPreConnect lets a linked lobby session leave the login space for the lobby only.
    private boolean awaitsLobbyRelease(Player player, Waiter w) {
        return !w.serverName.equalsIgnoreCase(lobbyServer) && releasedToLobby(player);
    }

    // The login gate repeats its release until such a player is in the lobby.
    private boolean releasedToLobby(Player player) {
        UUID id = player.getUniqueId();
        return usesLobby(id) && !linkWaived(id) && inLogin(player);
    }

    private void dropUnlinked(Player player) {
        if (linkWaived(player.getUniqueId())) {
            entryDisconnect(player, "此游戏身份已被禁止登录。", "This game identity is barred.");
            return;
        }
        player.sendMessage(Component.text(
                FelisVelocityPlugin.zh(player) ? "你的账户已不再绑定。请重连以重新登录。"
                        : "Your account is no longer linked. Reconnect to sign in again.",
                NamedTextColor.RED));
    }

    private void endWait(Player player, Component line) {
        player.sendMessage(line);
        disconnectAutomaticWait(player, line);
    }

    // A failed wait ends the connection of a player parked in the login space, which is no place to stay.
    private void disconnectAutomaticWait(Player player, Component reason) {
        UUID id = player.getUniqueId();
        boolean parked = !usesLobby(id) || linkWaived(id);
        if (parked && inLogin(player)) {
            player.disconnect(reason);
        }
    }

    private Poll poll(String serverName) {
        try {
            ServerView status = api.serverStatus(serverName);
            // The registry refreshes every 15 s, so a server that just came up may still be registered at its old address or not at all.
            registry.observe(status);
            return new Poll(Optional.of(status), false);
        } catch (LinkException ex) {
            return new Poll(Optional.empty(), outage(ex));
        }
    }

    // Renew waits while startup progresses; stop waiting after cancellation or exhausted retries.
    private boolean stillComing(Player player, boolean zh, Waiter w, ServerView status, long now) {
        String label = registry.label(w.serverName);
        if (status.startGaveUp()) {
            endWait(player, status.awaitsResources() ? noRoomToStart(zh, label) : startFailed(zh, label));
            return false;
        }
        boolean stopped = DESIRED_STOPPED.equalsIgnoreCase(status.desiredState());
        boolean hibernated = DESIRED_HIBERNATED.equalsIgnoreCase(status.desiredState());
        if (!stopped && !hibernated) {
            w.cooldownOver(now);
        }
        if (w.cooling || hibernated) {
            return wakeAgain(player, zh, w, now);
        }
        if (stopped) {
            // felis-api reads an informer cache, so the first poll after a wake may show the old desired state, and two in a row are a stop.
            if (w.stopSeen) {
                endWait(player, Component.text(
                        zh ? "「" + label + "」已被停止，不再为你排队。"
                           : "« " + label + " » was stopped, so you're no longer waiting for it.",
                        NamedTextColor.YELLOW));
                return false;
            }
            w.stopSeen = true;
            return true;
        }
        w.stopSeen = false;
        w.deadlineMillis = now + WAIT_TIMEOUT_MILLIS;
        if (status.autoRestarts() > w.restartsSeen) {
            w.restartsSeen = status.autoRestarts();
            w.noticedMillis = now;
            player.sendMessage(Component.text(
                    zh ? "「" + label + "」启动超时，正在自动重试（第 " + w.restartsSeen + " 次）……"
                       : "« " + label + " » timed out starting; retrying automatically (attempt "
                         + w.restartsSeen + ")…",
                    NamedTextColor.YELLOW));
        } else if (now - w.noticedMillis >= PROGRESS_NOTICE_MILLIS) {
            w.noticedMillis = now;
            long minutes = (now - w.sinceMillis) / 60_000L;
            player.sendMessage(Component.text(
                    status.awaitsResources() ? noRoomYet(zh, label, minutes) : stillStarting(zh, label, minutes),
                    NamedTextColor.GRAY));
        }
        return true;
    }

    private static String stillStarting(boolean zh, String label, long minutes) {
        return zh ? "「" + label + "」仍在启动（已等 " + minutes + " 分钟），就绪后会自动把你传送过去。"
                  : "« " + label + " » is still starting (" + minutes + " min so far); you'll be moved in when it's ready.";
    }

    private static String noRoomYet(boolean zh, String label, long minutes) {
        return zh ? "「" + label + "」正在等主机空出内存或 CPU（已等 " + minutes + " 分钟），空出后会继续启动并把你传送过去。"
                    + "可以请服主或管理员停止其他服务器。"
                  : "« " + label + " » is waiting for the host to free memory or CPU (" + minutes + " min so far). "
                    + "It continues once there is room, and you'll be moved in. "
                    + "You can ask the owner or an administrator to stop another server.";
    }

    private static Component noRoomToStart(boolean zh, String label) {
        return Component.text(
                zh ? "主机内存或 CPU 不足，「" + label + "」没能启动。请服主或管理员停止其他服务器，或调低这台服务器的内存，再在面板重新启动。"
                   : "« " + label + " » couldn't start: the host is short of memory or CPU. Ask the owner or an administrator "
                     + "to stop another server or lower this server's memory, then start it again in the panel.",
                NamedTextColor.RED);
    }

    // Nothing starts a server whose wake met the cooldown, or that hibernated under a waiting player, unless it is asked again.
    private boolean wakeAgain(Player player, boolean zh, Waiter w, long now) {
        w.deadlineMillis = now + WAIT_TIMEOUT_MILLIS;
        if (now < w.nextWakeMillis) {
            return true;
        }
        w.nextWakeMillis = now + WAKE_RETRY_MILLIS;
        String label = registry.label(w.serverName);
        try {
            api.wake(w.serverName, player.getUniqueId());
        } catch (LinkException e) {
            if (e.statusCode() == 429) {
                waitNotice(player, w, now, notYetText(zh, label, e, cooldownText(zh, label)));
                return true;
            }
            if (outage(e)) {
                outageNotice(player, zh, w, now);
                return true;
            }
            endWait(player, wakeRefusal(player, w.serverName, e));
            return false;
        }
        w.cooldownOver(now);
        player.sendMessage(Component.text(startingText(zh, label), NamedTextColor.GRAY));
        return true;
    }

    private static String cooldownText(boolean zh, String label) {
        return zh ? "「" + label + "」仍处于启动冷却中，冷却结束后会自动启动，就绪后把你传送过去。"
                  : "« " + label + " » is still in its start cooldown. It starts once the cooldown ends,"
                    + " and you'll be moved in when it's ready.";
    }

    private void outageNotice(Player player, boolean zh, Waiter w, long now) {
        waitNotice(player, w, now, outageText(zh, registry.label(w.serverName)));
    }

    private static String outageText(boolean zh, String label) {
        return zh ? "Felis 服务暂时不可用，你仍在排队等待「" + label + "」，服务恢复且服务器就绪后会自动把你传送过去。"
                  : "Felis is temporarily unavailable. You're still waiting for « " + label
                    + " » and will be moved in when it's ready.";
    }

    private static void waitNotice(Player player, Waiter w, long now, String text) {
        if (now - w.noticedMillis < PROGRESS_NOTICE_MILLIS) {
            return;
        }
        w.noticedMillis = now;
        player.sendMessage(Component.text(text, NamedTextColor.GRAY));
    }

    // Two 5xx codes are felis-api's answer about the server itself.
    private static boolean outage(LinkException e) {
        return switch (e.errorCode()) {
            case "at_capacity", "node_unavailable" -> false;
            default -> e.outage();
        };
    }

    /** Answers a player who asks for the server they are on, which ends their wait for another one; false when they are elsewhere. */
    boolean alreadyOn(Player player, String serverName) {
        if (player.getCurrentServer().filter(on -> serverNamed(on.getServer(), serverName)).isEmpty()) {
            return false;
        }
        boolean zh = FelisVelocityPlugin.zh(player);
        String here = registry.label(serverName);
        Waiter ended = waiting.remove(player.getUniqueId());
        if (ended == null) {
            player.sendMessage(Component.text(
                    zh ? "你已经在「" + here + "」了。" : "You're already on « " + here + " ».", NamedTextColor.YELLOW));
            return true;
        }
        String other = registry.label(ended.serverName);
        player.sendMessage(Component.text(
                zh ? "已取消等待「" + other + "」，你会留在「" + here + "」。"
                   : "You're no longer waiting for « " + other + " ». You'll stay on « " + here + " ».",
                NamedTextColor.GREEN));
        return true;
    }

    private void authorizeAndWait(Player player, String serverName, boolean fromMenu) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        if (alreadyOn(player, serverName)) {
            return;
        }
        // A second click must not wake the server again or restart the wait.
        Waiter queued = waiting.get(id);
        if (queued != null && queued.serverName.equalsIgnoreCase(serverName)) {
            String label = registry.label(queued.serverName);
            player.sendMessage(Component.text(
                    (zh ? "你已在排队等待「" + label + "」，就绪后会自动把你传送过去。"
                        : "You're already waiting for « " + label + " » — you'll be moved in when it's ready.")
                            + stayHint(player, zh), NamedTextColor.GRAY));
            return;
        }
        if (!authorizing.add(id)) {
            player.sendMessage(Component.text(
                    zh ? "上一个请求还在处理，请稍候。" : "Still working on your last request — hold on a moment.",
                    NamedTextColor.GRAY));
            return;
        }
        boolean taken = plugin.async(player, () -> {
            try {
                authorizeEntry(player, zh, serverName, fromMenu);
            } finally {
                authorizing.remove(id);
            }
        });
        if (!taken) {
            authorizing.remove(id);
        }
    }

    private void authorizeEntry(Player player, boolean zh, String serverName, boolean fromMenu) {
        UUID id = player.getUniqueId();
        try {
            boolean linked = linked(id);
            if (!linked && linkWaived(id)) {
                dropUnlinked(player);
                return;
            }
            if (!linked) {
                player.sendMessage(Component.text(
                        zh ? "请先完成登录，再加入服务器。"
                           : "Finish signing in before joining a server.", NamedTextColor.YELLOW));
                return;
            }
        } catch (LinkException e) {
            log.warn("Felis: could not verify queue entry for {} (status={}): {}",
                    id, e.statusCode(), e.getMessage());
            player.sendMessage(Component.text(
                    zh ? "登录验证暂时不可用，请稍后重试。"
                       : "Login verification is temporarily unavailable. Please wait and try again.",
                    NamedTextColor.RED));
            return;
        }
        if (joinIfRunning(player, serverName, fromMenu)) {
            return;
        }
        wakeAndWaitLinked(player, serverName, fromMenu).ifPresent(refusal -> player.sendMessage(refusal));
    }

    // Join running servers directly; stopped servers still require policy-gated wake admission.
    private boolean joinIfRunning(Player player, String serverName, boolean fromMenu) {
        ServerView status;
        try {
            status = api.serverStatus(serverName);
        } catch (LinkException e) {
            return false;
        }
        registry.observe(status);
        Optional<RegisteredServer> backend = joinable(status);
        if (backend.isEmpty()) {
            return false; // down, or up but not listed or addressed yet → the queue waits for it
        }
        MenuTransferListener listener = menuListener;
        if (fromMenu && listener != null) {
            listener.onReady(player, serverName);
        }
        transfer(player, serverName, backend.get(), fromMenu, 1);
        return true;
    }

    // Call only after the authoritative link check; the result is the refusal of a start the player cannot wait for.
    private Optional<Component> wakeAndWaitLinked(Player player, String serverName, boolean fromMenu) {
        UUID id = player.getUniqueId();
        String label = registry.label(serverName);
        Waiter waiter = new Waiter(serverName, clock.getAsLong(), fromMenu, 0);
        if (serverName.equalsIgnoreCase(lobbyServer)) {
            // The platform keeps the lobby running itself, and felis-api refuses to wake it.
            waitStarted(player, zh -> startingText(zh, label));
            queue(player, waiter);
            return Optional.empty();
        }
        try {
            // A server that is up answers ready without a wake, so the player is not told it is starting.
            if (!api.wake(serverName, id).ready()) {
                waitStarted(player, zh -> startingText(zh, label));
            }
        } catch (LinkException e) {
            if (e.statusCode() != 429) {
                return Optional.of(wakeRefusal(player, serverName, e));
            }
            waiter.cooling = true;
            waiter.nextWakeMillis = waiter.sinceMillis + WAKE_RETRY_MILLIS;
            waitStarted(player, zh -> notYetText(zh, label, e, justStartedText(zh, label)));
        }
        queue(player, waiter);
        return Optional.empty();
    }

    private void waitStarted(Player player, Function<Boolean, String> text) {
        player.sendMessage(FelisVelocityPlugin.localized(player,
                zh -> Component.text(text.apply(zh) + stayHint(player, zh), NamedTextColor.GRAY)));
    }

    private static String justStartedText(boolean zh, String label) {
        return zh ? "「" + label + "」不久前刚启动过，启动冷却结束后会自动启动，就绪后把你传送过去。"
                  : "« " + label + " » was started not long ago. It starts again once the start cooldown ends,"
                    + " and you'll be moved in when it's ready.";
    }

    // felis-api answers 429 for its start cooldown, for a stop announced to the players and for short work on the world.
    private static String notYetText(boolean zh, String label, LinkException e, String cooldown) {
        return switch (e.errorCode()) {
            case "stopping" ->
                    zh ? "「" + label + "」正在停止，停止后会自动重新启动，就绪后把你传送过去。"
                       : "« " + label + " » is shutting down. It starts again afterwards, and you'll be moved in when it's ready.";
            case "world_busy" ->
                    zh ? "「" + label + "」正在备份或保存文件，完成后会自动启动，就绪后把你传送过去。"
                       : "« " + label + " » is being backed up or having files saved. It starts afterwards,"
                         + " and you'll be moved in when it's ready.";
            default -> cooldown;
        };
    }

    private static String startingText(boolean zh, String label) {
        return zh ? "正在启动「" + label + "」——就绪后会自动把你传送过去。"
                  : "Starting « " + label + " » — you'll be moved in automatically.";
    }

    private Component wakeRefusal(Player player, String serverName, LinkException e) {
        String label = registry.label(serverName);
        if (wakeReason(true, label, e) != null) {
            return FelisVelocityPlugin.localized(player, zh -> wakeReason(zh, label, e));
        }
        log.warn("Felis: wake {} failed (status={}): {}", serverName, e.statusCode(), e.getMessage());
        return FelisVelocityPlugin.localized(player, zh -> Component.text(
                zh ? "现在无法启动「" + label + "」。请稍后再试。"
                   : "Couldn't start « " + label + " » right now. Try again shortly.",
                NamedTextColor.RED));
    }

    // Null when felis-api's answer says nothing a player can use.
    private static Component wakeReason(boolean zh, String label, LinkException e) {
        if (e.statusCode() == 403) {
            return Component.text(notAllowed(zh, label, e.errorCode()), NamedTextColor.YELLOW);
        }
        return switch (e.errorCode()) {
            case "maintenance_in_progress" -> Component.text(
                    zh ? "「" + label + "」正在维护（回档或迁移），请稍后再试。"
                       : "« " + label + " » is under maintenance (restore or migration)."
                         + " Please try again shortly.",
                    NamedTextColor.YELLOW);
            case "world_reclaiming" -> Component.text(
                    zh ? "「" + label + "」闲置太久，世界正在归档回收，现在不能启动。"
                         + "回收后它会变成可认领的空服，旧世界留在归档里。"
                       : "« " + label + " » sat idle too long and its world is being archived, so it can't start."
                         + " Afterwards it becomes a claimable empty server; the old world stays in the archive.",
                    NamedTextColor.YELLOW);
            case "server_retiring" -> Component.text(
                    zh ? "「" + label + "」已被放弃或正在删除，不能启动。"
                       : "« " + label + " » has been given up or is being deleted, so it can't be started.",
                    NamedTextColor.YELLOW);
            case "start_failed" -> startFailed(zh, label);
            case "disk_full" -> Component.text(
                    zh ? "「" + label + "」的磁盘已满或用量无法确认，不能启动。服主需要先在面板清理文件或调大存储。"
                       : "« " + label + " » can't start: its disk is full, or its disk usage can't be confirmed."
                         + " The owner has to free space or increase its storage in the panel first.",
                    NamedTextColor.YELLOW);
            case "node_operation_busy" -> Component.text(
                    zh ? "主机正在维护，暂时无法启动「" + label + "」。请稍后再试。"
                       : "The host is under maintenance, so « " + label + " » can't start right now."
                         + " Please try again later.",
                    NamedTextColor.YELLOW);
            case "at_capacity" -> Component.text(
                    zh ? "同时运行的服务器已达上限，暂时无法启动「" + label + "」。请等其他服务器停止后再试，或联系管理员。"
                       : "The limit on running servers has been reached, so « " + label + " » can't start right now."
                         + " Try again once another server stops, or contact an administrator.",
                    NamedTextColor.YELLOW);
            case "node_unavailable" -> Component.text(
                    zh ? "「" + label + "」所在的执行节点目前不可用，暂时无法启动。请稍后再试。"
                       : "The node that runs « " + label + " » is unavailable, so it can't start right now."
                         + " Please try again later.",
                    NamedTextColor.YELLOW);
            default -> null;
        };
    }

    private static String notAllowed(boolean zh, String label, String code) {
        return switch (code) {
            case "link_unconfirmed" ->
                    zh ? "此游戏账号由 Felis 面板直接关联，尚未在游戏内确认，因此无法启动「" + label + "」。"
                         + "请先在面板中启动它，或进入任意运行中的服务器，执行 /link，再在面板的「账户」页面输入绑定码。"
                       : "This Minecraft account was linked from the Felis panel and hasn't been confirmed in game,"
                         + " so it can't start « " + label + " ». Start it in the panel or join any running server,"
                         + " run /link, then enter the code on the panel's Account page.";
            case "wake_unclaimed" ->
                    zh ? "「" + label + "」没有在运行，也还没有服主。在面板认领后即可启动，也可以请管理员启动。"
                       : "« " + label + " » isn't running and has no owner yet. Claim it in the panel to start it,"
                         + " or ask an administrator to start it.";
            case "wake_not_listed" ->
                    zh ? "「" + label + "」没有在运行，你不在它的唤醒名单中，不能启动它。请联系服主或管理员启动，启动后再加入。"
                         + "如果这是你的服务器，请先运行 /link 关联面板账户。"
                       : "« " + label + " » isn't running, and you're not on its wake list, so you can't start it."
                         + " Ask its owner or an administrator to start it, then join again."
                         + " If it's your server, run /link first to link your panel account.";
            case "wake_owner_only" ->
                    zh ? "「" + label + "」没有在运行，只有服主、协作者和管理员能启动它。请联系服主启动，启动后再加入。"
                         + "如果这是你的服务器，请先运行 /link 关联面板账户。"
                       : "« " + label + " » isn't running, and only its owner, collaborators and administrators can start it."
                         + " Ask its owner to start it, then join again."
                         + " If it's your server, run /link first to link your panel account.";
            case "wake_staff_only" ->
                    zh ? "「" + label + "」没有在运行，只有管理员和协作者能启动它。请联系管理员启动，启动后再加入。"
                       : "« " + label + " » isn't running, and only administrators and its collaborators can start it."
                         + " Ask an administrator to start it, then join again.";
            default ->
                    zh ? "「" + label + "」没有在运行，你不能启动它。请联系服主或管理员启动，启动后再加入。"
                       : "« " + label + " » isn't running, and you can't start it."
                         + " Ask its owner or an administrator to start it, then join again.";
        };
    }

    private static Component startFailed(boolean zh, String label) {
        return Component.text(
                zh ? "「" + label + "」启动失败或崩溃后已停止，不再自动启动。服主可以在面板查看原因后重新启动。"
                   : "« " + label + " » failed to start or stopped after crashing, and is no longer started automatically. "
                     + "The owner can check the reason in the panel and start it again.",
                NamedTextColor.RED);
    }

    private static Component wayBack(boolean zh) {
        return Component.text(
                        zh ? "想换服务器时，输入 /felis lobby 回到大厅。" : "To switch servers, type /felis lobby to return to the lobby.",
                        NamedTextColor.GRAY)
                .clickEvent(ClickEvent.runCommand("/felis lobby"));
    }

    // Retry unexplained connection failures only; explicit refusal or preemption terminates transfer immediately.
    private void transfer(Player player, String serverName, RegisteredServer backend,
                          boolean fromMenu, int attempt) {
        if (replaced(proxy, player)) {
            return;
        }
        if (!usesLobby(player.getUniqueId())) {
            exits.put(player.getUniqueId(), serverName);
        }
        boolean gateMoves = serverName.equalsIgnoreCase(lobbyServer) && releasedToLobby(player);
        player.createConnectionRequest(backend).connect().whenComplete((result, err) -> {
            if (replaced(proxy, player) || returns.containsKey(player.getUniqueId())) {
                return;
            }
            boolean landed = err == null && (result == null || result.isSuccessful());
            if (landed && fromMenu) {
                player.sendMessage(wayBack(FelisVelocityPlugin.zh(player)));
            }
            if (landed) {
                return;
            }
            if (gateMoves && err == null && metAnotherMove(result.getStatus())) {
                return; // the login gate's own release brings the player to the lobby
            }
            plugin.stats().count(ProxyStats.Event.TRANSFER_FAILED);
            log.warn("Felis: transfer of {} to {} failed (attempt {}/{}): {}", player.getUniqueId(), serverName,
                    attempt, TRANSFER_ATTEMPTS, err != null ? err.toString() : result.getStatus());
            boolean zh = FelisVelocityPlugin.zh(player);
            String label = registry.label(serverName);
            boolean unexplained = err != null
                    || (result.getStatus() == ConnectionRequestBuilder.Status.SERVER_DISCONNECTED
                        && result.getReasonComponent().isEmpty());
            // putIfAbsent: a player who queued for another server meanwhile keeps that wait.
            if (unexplained && attempt < TRANSFER_ATTEMPTS
                    && waiting.putIfAbsent(player.getUniqueId(),
                            new Waiter(serverName, clock.getAsLong(), fromMenu, attempt)) == null) {
                player.sendMessage(Component.text(
                        zh ? "没能连上「" + label + "」，稍后自动重试……"
                           : "Couldn't reach « " + label + " »; trying again shortly…",
                        NamedTextColor.YELLOW));
                return;
            }
            Component line = Component.text(
                    zh ? "无法把你连接到「" + label + "」。"
                       : "Couldn't connect you to « " + label + " ».",
                    NamedTextColor.RED);
            // A backend that refuses the login says why (ban, whitelist, full, mods), so its own reason is shown.
            Optional<Component> reason = result == null ? Optional.empty() : result.getReasonComponent();
            line = reason.isPresent()
                    ? line.append(Component.text(zh ? " 原因：" : " Reason: ", NamedTextColor.RED))
                          .append(reason.get())
                    : line.append(Component.text(zh ? "请重试。" : " Please try again.", NamedTextColor.RED));
            if (waiting.containsKey(player.getUniqueId())) {
                player.sendMessage(line); // the wait for another server goes on
                return;
            }
            endWait(player, line);
        });
    }

    private static boolean metAnotherMove(ConnectionRequestBuilder.Status status) {
        return switch (status) {
            case ALREADY_CONNECTED, CONNECTION_IN_PROGRESS, CONNECTION_CANCELLED -> true;
            default -> false;
        };
    }

    private Optional<RegisteredServer> login() {
        return proxy.getServer(loginServer);
    }

    private static boolean serverNamed(RegisteredServer server, String name) {
        return server.getServerInfo().getName().equalsIgnoreCase(name);
    }

    private static Optional<String> virtualHost(Player player) {
        return player.getVirtualHost()
                .map(InetSocketAddress::getHostString)
                .map(s -> s.toLowerCase(Locale.ROOT));
    }

    private record Dial(String serverName, int attempt, long atMillis) {
    }

    private record Return(String serverName, Optional<String> host, long untilMillis) {
    }

    // A server felis-api no longer knows has no status either, but that is no outage.
    private record Poll(Optional<ServerView> status, boolean outage) {
    }

    private static final class Waiter {
        final String serverName;
        final boolean fromMenu; // true → notify the felis:control face on transfer
        final int attempts; // dials into serverName already made and failed
        // Only the drain touches these, and the ticking flag orders its ticks, so they need no further synchronization.
        long sinceMillis;
        long deadlineMillis;
        long noticedMillis;
        int restartsSeen;
        boolean stopSeen;
        boolean cooling; // the last wake met the cooldown, so nothing is starting yet
        boolean checkFailed; // a failing identity check has been logged
        boolean moveAnnounced;
        long nextWakeMillis;
        long nextDialMillis;

        Waiter(String serverName, long nowMillis, boolean fromMenu, int attempts) {
            this.serverName = serverName;
            this.fromMenu = fromMenu;
            this.attempts = attempts;
            this.sinceMillis = nowMillis;
            this.deadlineMillis = nowMillis + WAIT_TIMEOUT_MILLIS;
            this.noticedMillis = nowMillis;
        }

        // The total limit covers the start itself, so time spent in the cooldown does not count toward it.
        void cooldownOver(long nowMillis) {
            if (!cooling) {
                return;
            }
            cooling = false;
            sinceMillis = nowMillis;
            noticedMillis = nowMillis;
        }

        boolean expired(long nowMillis) {
            return nowMillis - sinceMillis > MAX_WAIT_MILLIS;
        }
    }

    interface MenuTransferListener {
        void onReady(Player player, String serverName);
    }
}
