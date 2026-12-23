package best.lolicon.felis.velocity;

import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.FelisApiClient;
import best.lolicon.felis.link.LinkException;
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
import java.util.function.LongSupplier;

/** Host-based routing and the waiting queue: login first, then the requested backend, or the lobby while it wakes. */
public final class WaitingRouter {
    private static final long WAIT_TIMEOUT_MILLIS = 120_000L; // renewed by each poll that shows the server still coming up
    private static final long MAX_WAIT_MILLIS = 60 * 60_000L; // backstop for a start whose status never moves
    private static final long PROGRESS_NOTICE_MILLIS = 60_000L;
    private static final String DESIRED_STOPPED = "Stopped";
    private static final long LINK_GRACE_MILLIS = 10 * 60_000L; // a positive link answer may stand in for felis-api this long
    private static final long GATE_NOTICE_INTERVAL_MILLIS = 15_000L; // the gate retries its release; show a denial once per interval
    private static final int TRANSFER_ATTEMPTS = 3; // dials into a server that fails the connect without a reason
    private static final long BOUNCE_MILLIS = 60_000L; // a connection lost this soon after a queued move counts as a failed dial

    private final ProxyServer proxy;
    private final Logger log;
    private final FelisApiClient api;
    private final ServerRegistry registry;
    private final FelisVelocityPlugin plugin;
    private final String loginServer;
    private final String lobbyServer;

    private volatile EntryPolicy entryPolicy = EntryPolicy.legacy();
    private final Map<UUID, EntryPolicy> entrySessions = new ConcurrentHashMap<>();
    private final LinkGate links;
    private final Map<UUID, Waiter> waiting = new ConcurrentHashMap<>();
    private final Map<UUID, String> pendingTargets = new ConcurrentHashMap<>();
    private final Map<UUID, Long> lastGateNotice = new ConcurrentHashMap<>();
    private final Set<UUID> authorizing = ConcurrentHashMap.newKeySet(); // login releases and queue entries mid-authorization; drops the gate's repeated sends
    private final Map<UUID, Dial> lastDials = new ConcurrentHashMap<>(); // each player's last move out of the queue
    private final Map<UUID, String> exits = new ConcurrentHashMap<>(); // without a lobby: the one server a released player may leave the login space for
    private final AtomicBoolean ticking = new AtomicBoolean(false); // overlapping ticks would add load while felis-api is slow

    private volatile MenuTransferListener menuListener; // null until ControlChannel is wired in at init; read on the tick pool
    private volatile LongSupplier clock = System::currentTimeMillis; // tests move it to walk a long start

    WaitingRouter(ProxyServer proxy, Logger log, FelisApiClient api, ServerRegistry registry,
                  FelisVelocityPlugin plugin, String loginServer, String lobbyServer) {
        this.proxy = proxy;
        this.log = log;
        this.api = api;
        this.registry = registry;
        this.plugin = plugin;
        this.loginServer = loginServer;
        this.lobbyServer = lobbyServer;
        this.links = new LinkGate(api::linkStatus, LINK_GRACE_MILLIS, System::currentTimeMillis);
    }

    void setEntryPolicy(EntryPolicy policy) {
        this.entryPolicy = policy;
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
        if (!usesLobby(player.getUniqueId())) {
            UUID id = player.getUniqueId();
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
        Component line = Component.text(
                zh ? "「" + pending + "」拒绝了你的连接，已把你送到大厅。"
                   : "« " + pending + " » turned you away, so you're in the lobby instead.",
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
                entryDisconnect(player, "「" + targetName + "」已不可用。", "« " + targetName + " » is no longer available.");
            } else {
                log.warn("Felis: login release for {} could not read {}: {}", id, targetName, e.getMessage());
            }
            return; // an outage leaves the gate asking again
        }
        registry.observe(target);
        Optional<RegisteredServer> backend = joinable(target);
        if (backend.isPresent()) {
            transfer(player, targetName, backend.get(), false, 1);
            return;
        }
        boolean wake = wakesOffline(player, policyFor(id), fallback -> {
            pendingTargets.remove(id);
            transfer(player, fallback.getServerInfo().getName(), fallback, false, 1);
        });
        if (!wake) {
            return;
        }
        pendingTargets.remove(id, targetName);
        if (!wakeAndWaitLinked(player, targetName, false)) {
            startRefused(player);
        }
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
        return server.ready() ? registry.registered(server.name()) : Optional.empty();
    }

    private static void startRefused(Player player) {
        entryDisconnect(player, "服务器无法自动启动，请联系管理员检查启动权限、维护状态及资源。",
                "Automatic startup was refused. Contact the administrator to check permissions, maintenance and capacity.");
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
                    zh ? "登录验证暂时不可用，请稍候重试。"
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
        entrySessions.remove(id);
        waiting.remove(id);
        EntryPolicy policy = entryPolicy;
        if (!policy.requireAccountLink()) {
            return EventTask.async(() -> chooseAuthenticated(event, policy));
        }
        entrySessions.put(id, policy);
        pendingTargets.remove(id); // a reconnect must never inherit an earlier host
        Optional<ServerView> targetOpt = policyTarget(player, policy);
        if (targetOpt.isEmpty()) {
            return null; // unknown host also falls through to login
        }
        ServerView target = targetOpt.get();
        Optional<RegisteredServer> login = login();
        if (login.isEmpty()) {
            event.setInitialServer(null);
            player.disconnect(Component.text(
                    FelisVelocityPlugin.zh(player)
                            ? "Felis 登录网关不可用，请稍后重连。"
                            : "The Felis login gate is unavailable. Please reconnect shortly.",
                    NamedTextColor.RED));
            return null;
        }
        // login is the gate, not a destination: remembering it would loop the lobby release back into login
        if (!target.name().equalsIgnoreCase(loginServer)) {
            pendingTargets.put(id, target.name());
        }
        event.setInitialServer(login.get());
        return null;
    }

    private Optional<ServerView> policyTarget(Player player, EntryPolicy policy) {
        if (usesLobby(policy) && policy.mode() == EntryPolicy.Mode.LOBBY) {
            return Optional.ofNullable(registry.view(lobbyServer));
        }
        if (policy.mode() == EntryPolicy.Mode.DOMAIN) {
            Optional<ServerView> host = virtualHost(player).flatMap(registry::resolveByHost)
                    .filter(server -> !server.name().equalsIgnoreCase(loginServer));
            if (host.isPresent()) {
                return host;
            }
        }
        ServerView fallback = registry.view(policy.defaultServer());
        return Optional.ofNullable(fallback != null || !usesLobby(policy) ? fallback : registry.view(lobbyServer));
    }

    private void chooseAuthenticated(PlayerChooseInitialServerEvent event, EntryPolicy policy) {
        Player player = event.getPlayer();
        event.setInitialServer(null);
        pendingTargets.remove(player.getUniqueId());
        try {
            if (api.isBlacklisted(player.getUniqueId())) {
                entryDisconnect(player, "此游戏身份已被禁止登录。", "This game identity is barred.");
                return;
            }
            entrySessions.put(player.getUniqueId(), policy);
            ServerView target = policyTarget(player, policy).orElse(null);
            if (target == null) {
                entryDisconnect(player, "未配置此入口的目标服务器，请联系管理员。", "No destination is configured for this entry. Contact the administrator.");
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
            if (!wakesOffline(player, policy, event::setInitialServer)) {
                return;
            }
            String space = policy.waitingSpace() == EntryPolicy.WaitingSpace.LOGIN || !usesLobby(policy) ? loginServer : lobbyServer;
            ServerView spaceStatus = api.serverStatus(space);
            registry.observe(spaceStatus);
            Optional<RegisteredServer> waitingSpace = proxy.getServer(space);
            if (!spaceStatus.ready() || waitingSpace.isEmpty()) {
                entryDisconnect(player, "等待空间不可用，请联系管理员。", "The waiting space is unavailable. Contact the administrator.");
                return;
            }
            if (!wakeAndWaitLinked(player, target.name(), false)) {
                startRefused(player);
                return;
            }
            event.setInitialServer(waitingSpace.get());
        } catch (LinkException error) {
            log.warn("Felis: entry routing failed for {}: {}", player.getUniqueId(), error.getMessage());
            entryDisconnect(player, "身份或路由服务暂不可用，请稍后重连。", "Identity or routing service is unavailable. Reconnect later.");
        }
    }

    private static void entryDisconnect(Player player, String zh, String en) {
        player.disconnect(Component.text(FelisVelocityPlugin.zh(player) ? zh : en, NamedTextColor.RED));
    }

    // Recheck linking at the proxy boundary before honoring login's release request.
    @Subscribe
    public EventTask onServerPreConnect(ServerPreConnectEvent event) {
        if (linkWaived(event.getPlayer().getUniqueId())) {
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

        UUID id = player.getUniqueId();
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

        ServerView target = registry.view(targetName);
        if (target == null) {
            pendingTargets.remove(id, targetName);
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
            player.sendMessage(Component.text(
                    FelisVelocityPlugin.zh(player) ? "「" + targetName + "」已不可用。"
                       : "« " + targetName + " » is no longer available.", NamedTextColor.YELLOW));
            return;
        }
        Optional<RegisteredServer> backend = joinable(target);
        if (backend.isPresent()) {
            // pendingTargets stays until ServerConnectedEvent confirms the move, because Limbo and this router retry a failed connect.
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(backend.get()));
            return;
        }

        boolean wake = wakesOffline(player, policyFor(id), fallback -> {
            pendingTargets.remove(id);
            event.setResult(ServerPreConnectEvent.ServerResult.allowed(fallback));
        });
        if (!wake) {
            return;
        }
        pendingTargets.remove(id, targetName);
        event.setResult(ServerPreConnectEvent.ServerResult.allowed(event.getOriginalServer()));
        wakeAndWaitLinked(player, targetName, false);
    }

    @Subscribe
    public void onDisconnect(DisconnectEvent event) {
        UUID id = event.getPlayer().getUniqueId();
        exits.remove(id);
        lastDials.remove(id);
        pendingTargets.remove(id);
        entrySessions.remove(id);
        waiting.remove(id);
        lastGateNotice.remove(id);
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
        Optional<Component> reason = event.getServerKickReason();
        Optional<ServerView> status = poll(name);
        boolean stopped = status.filter(s -> DESIRED_STOPPED.equalsIgnoreCase(s.desiredState()) || s.startGaveUp()).isPresent();
        boolean comingBack = !stopped && status.filter(s -> reason.isEmpty() || !s.ready()).isPresent();
        EntryPolicy policy = policyFor(id);
        boolean lobbySession = usesLobby(policy) && !name.equalsIgnoreCase(lobbyServer);
        Optional<RegisteredServer> lobby = lobbySession ? proxy.getServer(lobbyServer) : Optional.empty();
        // The login gate releases a linked lobby session only into the lobby, so that session waits there.
        boolean waitInLobby = lobbySession && (policy.requireAccountLink() || policy.waitingSpace() == EntryPolicy.WaitingSpace.LOBBY);
        Optional<RegisteredServer> space = waitInLobby ? lobby : login();
        int failedDials = failedDials(id, name);
        if (comingBack && policy.offlineAction() == EntryPolicy.OfflineAction.WAKE && space.isPresent()
                && failedDials < TRANSFER_ATTEMPTS) {
            waiting.put(id, new Waiter(name, clock.getAsLong(), false, failedDials));
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(space.get(), Component.text(
                    zh ? "与「" + name + "」的连接中断了，它恢复后会自动把你送回去。"
                       : "Lost the connection to « " + name + " »; you'll be moved back in once it's up again.",
                    NamedTextColor.YELLOW)));
            return;
        }
        Optional<RegisteredServer> fallback = comingBack && policy.offlineAction() == EntryPolicy.OfflineAction.FALLBACK
                ? fallback(policy)
                : Optional.empty();
        if (fallback.isPresent()) {
            event.setResult(KickedFromServerEvent.RedirectPlayer.create(fallback.get(), Component.text(
                    zh ? "「" + name + "」暂时不可用，已把你送到备用服务器。"
                       : "« " + name + " » is unavailable for now, so you're on the fallback server.",
                    NamedTextColor.YELLOW)));
            return;
        }
        boolean redirect = lobby.isPresent();
        Component line = Component.text(
                zh ? "「" + name + (stopped ? "」已停止运行" : "」断开了你的连接") + (redirect ? "，已把你送回大厅。" : "。")
                   : "« " + name + (stopped ? " » has stopped" : " » disconnected you") + (redirect ? "; you're back in the lobby." : "."),
                NamedTextColor.RED);
        if (!stopped && reason.isPresent()) {
            line = line.append(Component.text(zh ? " 原因：" : " Reason: ", NamedTextColor.RED)).append(reason.get());
        }
        event.setResult(redirect
                ? KickedFromServerEvent.RedirectPlayer.create(lobby.get(), line)
                : KickedFromServerEvent.DisconnectPlayer.create(line));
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
        long now = System.currentTimeMillis();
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
            event.getPlayer().sendMessage(Component.text(
                    FelisVelocityPlugin.zh(event.getPlayer())
                            ? "正在等待「" + waiter.serverName + "」启动。服务器就绪后将自动连接。"
                            : "Waiting for « " + waiter.serverName + " » to start. Connection proceeds automatically when ready.",
                    NamedTextColor.GRAY));
        }
        if (!registry.isManaged(name)
                || name.equalsIgnoreCase(loginServer)
                || name.equalsIgnoreCase(lobbyServer)) {
            return; // system/static servers do not affect user-server activity
        }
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
        Map<String, Optional<ServerView>> polled = new HashMap<>(); // one status poll per distinct server
        for (Map.Entry<UUID, Waiter> e : new ArrayList<>(waiting.entrySet())) {
            UUID id = e.getKey();
            Waiter w = e.getValue();
            Optional<Player> player = proxy.getPlayer(id);
            if (player.isEmpty()) {
                waiting.remove(id); // player left the proxy
                continue;
            }
            if (linkWaived(id) && player.get().getCurrentServer().isEmpty()) {
                continue;
            }
            ServerView status = polled.computeIfAbsent(w.serverName, this::poll).orElse(null);
            if (status != null && status.ready()) {
                moveIn(player.get(), w, now);
            } else {
                keepWaiting(player.get(), w, status, now);
            }
        }
    }

    // Removing by waiter leaves a wait the player has meanwhile started for another server.
    private void keepWaiting(Player player, Waiter w, ServerView status, long now) {
        UUID id = player.getUniqueId();
        if (status != null && !stillComing(player, FelisVelocityPlugin.zh(player), w, status, now)) {
            waiting.remove(id, w);
        } else if (now > w.deadlineMillis || w.expired(now)) {
            waiting.remove(id, w);
            endWait(player, startTooSlow(player, w.serverName));
        }
    }

    private Component startTooSlow(Player player, String serverName) {
        boolean zh = FelisVelocityPlugin.zh(player);
        if (usesLobby(player.getUniqueId())) {
            return Component.text(
                    zh ? "「" + serverName + "」启动耗时超出预期。你可以稍后在大厅重试。"
                       : "« " + serverName + " » is taking longer than expected to start. You can try again from the lobby later.",
                    NamedTextColor.YELLOW);
        }
        return Component.text(
                zh ? "「" + serverName + "」启动耗时超出预期，请稍后重新连接。"
                   : "« " + serverName + " » is taking longer than expected to start. Reconnect later.",
                NamedTextColor.YELLOW);
    }

    private void moveIn(Player player, Waiter w, long now) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        if (w.expired(now)) {
            waiting.remove(id, w);
            endWait(player, Component.text(zh ? "等待「" + w.serverName + "」超时。"
                    : "Timed out waiting for « " + w.serverName + " ».", NamedTextColor.RED));
            return;
        }
        Optional<RegisteredServer> backend = registry.registered(w.serverName);
        if (backend.isEmpty()) {
            return; // ready but not yet registered → next tick
        }
        boolean linked;
        try {
            linked = linked(id);
        } catch (LinkException e) {
            return; // the identity is unconfirmed, so the player stays queued and a later tick asks again
        }
        if (!waiting.remove(id, w)) {
            return; // queued for another server meanwhile
        }
        if (!linked) {
            dropUnlinked(player);
            return;
        }
        player.sendMessage(Component.text(
                zh ? "「" + w.serverName + "」已就绪——正在把你传送过去……"
                   : "« " + w.serverName + " » is ready — moving you in…", NamedTextColor.GREEN));
        // Tell a menu-driven lobby its tile is live before the player is pulled off it; the proxy still performs the actual Connect just below.
        MenuTransferListener listener = menuListener;
        if (w.fromMenu && listener != null) {
            listener.onReady(player, w.serverName);
        }
        lastDials.put(id, new Dial(w.serverName, w.attempts + 1, now));
        transfer(player, w.serverName, backend.get(), w.fromMenu, w.attempts + 1);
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
        if (parked && player.getCurrentServer()
                .map(server -> serverNamed(server.getServer(), loginServer)).orElse(false)) {
            player.disconnect(reason);
        }
    }

    // poll is empty when felis-api does not answer, which waiters ride out until their window closes.
    private Optional<ServerView> poll(String serverName) {
        try {
            ServerView status = api.serverStatus(serverName);
            // The registry refreshes every 15 s, so a server that just came up may still be registered at its old address or not at all.
            if (status.ready()) {
                registry.observe(status);
            }
            return Optional.of(status);
        } catch (LinkException ex) {
            return Optional.empty();
        }
    }

    // Renew waits while startup progresses; stop waiting after cancellation or exhausted retries.
    private boolean stillComing(Player player, boolean zh, Waiter w, ServerView status, long now) {
        if (status.startGaveUp()) {
            endWait(player, startFailed(zh, w.serverName));
            return false;
        }
        if (DESIRED_STOPPED.equalsIgnoreCase(status.desiredState())) {
            // felis-api reads an informer cache, so the first poll after a wake may show the old desired state, and two in a row are a stop.
            if (w.stopSeen) {
                endWait(player, Component.text(
                        zh ? "「" + w.serverName + "」已被停止，不再为你排队。"
                           : "« " + w.serverName + " » was stopped, so you're no longer waiting for it.",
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
                    zh ? "「" + w.serverName + "」启动超时，正在自动重试（第 " + w.restartsSeen + " 次）……"
                       : "« " + w.serverName + " » timed out starting; retrying automatically (attempt "
                         + w.restartsSeen + ")…",
                    NamedTextColor.YELLOW));
        } else if (now - w.noticedMillis >= PROGRESS_NOTICE_MILLIS) {
            w.noticedMillis = now;
            long minutes = (now - w.sinceMillis) / 60_000L;
            player.sendMessage(Component.text(
                    zh ? "「" + w.serverName + "」仍在启动（已等 " + minutes + " 分钟），就绪后会自动把你传送过去。"
                       : "« " + w.serverName + " » is still starting (" + minutes + " min so far); "
                         + "you'll be moved in when it's ready.",
                    NamedTextColor.GRAY));
        }
        return true;
    }

    private void authorizeAndWait(Player player, String serverName, boolean fromMenu) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        // Joining the current server is a no-op across menu, command, and invite paths.
        if (player.getCurrentServer()
                .map(sc -> sc.getServerInfo().getName().equalsIgnoreCase(serverName))
                .orElse(false)) {
            player.sendMessage(Component.text(
                    zh ? "你已经在「" + serverName + "」了。"
                       : "You're already on « " + serverName + " ».", NamedTextColor.YELLOW));
            return;
        }
        // A second click must not wake the server again or restart the wait.
        Waiter queued = waiting.get(id);
        if (queued != null && queued.serverName.equalsIgnoreCase(serverName)) {
            player.sendMessage(Component.text(
                    zh ? "你已在排队等待「" + queued.serverName + "」，就绪后会自动把你传送过去。"
                       : "You're already waiting for « " + queued.serverName + " » — you'll be moved in when it's ready.",
                    NamedTextColor.GRAY));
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
            if (!linked(id)) {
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
                       : "Login verification is temporarily unavailable. Please try again shortly.",
                    NamedTextColor.RED));
            return;
        }
        if (joinIfRunning(player, serverName, fromMenu)) {
            return;
        }
        wakeAndWaitLinked(player, serverName, fromMenu);
    }

    // Join running servers directly; stopped servers still require policy-gated wake admission.
    private boolean joinIfRunning(Player player, String serverName, boolean fromMenu) {
        ServerView status;
        try {
            status = api.serverStatus(serverName);
        } catch (LinkException e) {
            return false;
        }
        if (!status.ready()) {
            return false;
        }
        registry.observe(status);
        Optional<RegisteredServer> backend = joinable(status);
        if (backend.isEmpty()) {
            return false; // up, but not listed or addressed yet → the queue waits for it
        }
        MenuTransferListener listener = menuListener;
        if (fromMenu && listener != null) {
            listener.onReady(player, serverName);
        }
        transfer(player, serverName, backend.get(), fromMenu, 1);
        return true;
    }

    // Call only after the authoritative link check; false means the start was refused and the player told why.
    private boolean wakeAndWaitLinked(Player player, String serverName, boolean fromMenu) {
        UUID id = player.getUniqueId();
        boolean zh = FelisVelocityPlugin.zh(player);
        boolean up = false;
        try {
            // A server that is up answers ready without a wake, so the player is not told it is starting.
            up = api.wake(serverName, id).ready();
        } catch (LinkException e) {
            // 429 means a wake is already in flight, so the player joins that wait.
            if (e.statusCode() != 429) {
                player.sendMessage(wakeRefusal(zh, serverName, e));
                return false;
            }
        }
        if (!up) {
            player.sendMessage(Component.text(
                    zh ? "正在启动「" + serverName + "」——就绪后会自动把你传送过去。"
                       : "Starting « " + serverName + " » — you'll be moved in automatically.",
                    NamedTextColor.GRAY));
        }
        waiting.put(id, new Waiter(serverName, clock.getAsLong(), fromMenu, 0));
        return true;
    }

    private Component wakeRefusal(boolean zh, String serverName, LinkException e) {
        if (e.statusCode() == 403) {
            return Component.text(
                    zh ? "你无权启动「" + serverName + "」。"
                       : "You're not allowed to start « " + serverName + " ».", NamedTextColor.RED);
        }
        return switch (e.errorCode()) {
            case "maintenance_in_progress" -> Component.text(
                    zh ? "「" + serverName + "」正在维护（回档、备份或改文件），请稍后再试。"
                       : "« " + serverName + " » is under maintenance (restore, backup or file edit)."
                         + " Please try again shortly.",
                    NamedTextColor.YELLOW);
            case "world_reclaiming" -> Component.text(
                    zh ? "「" + serverName + "」闲置太久，世界正在归档回收，现在不能启动。"
                         + "回收后它会变成可认领的空服，旧世界留在归档里。"
                       : "« " + serverName + " » sat idle too long and its world is being archived, so it can't start."
                         + " Afterwards it becomes a claimable empty server; the old world stays in the archive.",
                    NamedTextColor.YELLOW);
            case "server_retiring" -> Component.text(
                    zh ? "「" + serverName + "」已被放弃或正在删除，不能启动。"
                       : "« " + serverName + " » has been given up or is being deleted, so it can't be started.",
                    NamedTextColor.YELLOW);
            case "start_failed" -> startFailed(zh, serverName);
            case "at_capacity" -> Component.text(
                    zh ? "集群当前已满——「" + serverName + "」暂时无法启动。请稍后再试。"
                       : "The cluster is at capacity right now — « " + serverName
                         + " » can't start. Please try again later.",
                    NamedTextColor.YELLOW);
            default -> {
                log.warn("Felis: wake {} failed (status={}): {}", serverName, e.statusCode(), e.getMessage());
                yield Component.text(
                        zh ? "现在无法启动「" + serverName + "」。请稍后再试。"
                           : "Couldn't start « " + serverName + " » right now. Try again shortly.",
                        NamedTextColor.RED);
            }
        };
    }

    private static Component startFailed(boolean zh, String serverName) {
        return Component.text(
                zh ? "「" + serverName + "」启动失败，自动重试也已用完。服主可以在面板查看日志后重新启动。"
                   : "« " + serverName + " » failed to start and its automatic retries are spent. "
                     + "The owner can check its log in the panel and start it again.",
                NamedTextColor.RED);
    }

    // Retry unexplained connection failures only; explicit refusal or preemption terminates transfer immediately.
    private void transfer(Player player, String serverName, RegisteredServer backend,
                          boolean fromMenu, int attempt) {
        if (!usesLobby(player.getUniqueId())) {
            exits.put(player.getUniqueId(), serverName);
        }
        player.createConnectionRequest(backend).connect().whenComplete((result, err) -> {
            if (err == null && (result == null || result.isSuccessful())) {
                return;
            }
            plugin.stats().count(ProxyStats.Event.TRANSFER_FAILED);
            log.warn("Felis: transfer of {} to {} failed (attempt {}/{}): {}", player.getUniqueId(), serverName,
                    attempt, TRANSFER_ATTEMPTS, err != null ? err.toString() : result.getStatus());
            boolean zh = FelisVelocityPlugin.zh(player);
            boolean unexplained = err != null
                    || (result.getStatus() == ConnectionRequestBuilder.Status.SERVER_DISCONNECTED
                        && result.getReasonComponent().isEmpty());
            // putIfAbsent: a player who queued for another server meanwhile keeps that wait.
            if (unexplained && attempt < TRANSFER_ATTEMPTS
                    && waiting.putIfAbsent(player.getUniqueId(),
                            new Waiter(serverName, clock.getAsLong(), fromMenu, attempt)) == null) {
                player.sendMessage(Component.text(
                        zh ? "没能连上「" + serverName + "」，稍后自动重试……"
                           : "Couldn't reach « " + serverName + " »; trying again shortly…",
                        NamedTextColor.YELLOW));
                return;
            }
            Component line = Component.text(
                    zh ? "无法把你连接到「" + serverName + "」。"
                       : "Couldn't connect you to « " + serverName + " ».",
                    NamedTextColor.RED);
            // A backend that refuses the login says why (ban, whitelist, full, mods), so its own reason is shown.
            Optional<Component> reason = result == null ? Optional.empty() : result.getReasonComponent();
            line = reason.isPresent()
                    ? line.append(Component.text(zh ? " 原因：" : " Reason: ", NamedTextColor.RED))
                          .append(reason.get())
                    : line.append(Component.text(zh ? "请重试。" : " Please try again.", NamedTextColor.RED));
            endWait(player, line);
        });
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

    private static final class Waiter {
        final String serverName;
        final boolean fromMenu; // true → notify the felis:control face on transfer
        final long sinceMillis;
        final int attempts; // dials into serverName already made and failed
        // Only the drain touches these, and the ticking flag orders its ticks, so they need no further synchronization.
        long deadlineMillis;
        long noticedMillis;
        int restartsSeen;
        boolean stopSeen;

        Waiter(String serverName, long nowMillis, boolean fromMenu, int attempts) {
            this.serverName = serverName;
            this.fromMenu = fromMenu;
            this.attempts = attempts;
            this.sinceMillis = nowMillis;
            this.deadlineMillis = nowMillis + WAIT_TIMEOUT_MILLIS;
            this.noticedMillis = nowMillis;
        }

        boolean expired(long nowMillis) {
            return nowMillis - sinceMillis > MAX_WAIT_MILLIS;
        }
    }

    interface MenuTransferListener {
        void onReady(Player player, String serverName);
    }
}
