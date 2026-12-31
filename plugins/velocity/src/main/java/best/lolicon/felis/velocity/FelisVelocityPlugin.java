package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ConsoleUrls;
import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.FelisApiClient;
import best.lolicon.felis.link.LinkCode;
import best.lolicon.felis.link.LinkException;
import best.lolicon.felis.link.ModTags;
import best.lolicon.felis.link.MonotonicClock;
import best.lolicon.felis.link.OpLoginView;
import best.lolicon.felis.link.OutageTracker;
import best.lolicon.felis.link.ServerText;
import best.lolicon.felis.link.ServerView;

import com.google.inject.Inject;
import com.mojang.brigadier.Command;
import com.mojang.brigadier.arguments.StringArgumentType;
import com.mojang.brigadier.builder.LiteralArgumentBuilder;
import com.mojang.brigadier.suggestion.Suggestions;
import com.mojang.brigadier.suggestion.SuggestionsBuilder;
import com.mojang.brigadier.tree.LiteralCommandNode;
import com.velocitypowered.api.command.BrigadierCommand;
import com.velocitypowered.api.command.CommandManager;
import com.velocitypowered.api.command.CommandMeta;
import com.velocitypowered.api.command.CommandSource;
import com.velocitypowered.api.command.VelocityBrigadierMessage;
import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.connection.DisconnectEvent;
import com.velocitypowered.api.event.proxy.ProxyInitializeEvent;
import com.velocitypowered.api.event.proxy.ProxyShutdownEvent;
import com.velocitypowered.api.plugin.Plugin;
import com.velocitypowered.api.plugin.PluginManager;
import com.velocitypowered.api.plugin.annotation.DataDirectory;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.ServerConnection;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.event.HoverEvent;
import net.kyori.adventure.text.format.NamedTextColor;
import org.slf4j.Logger;

import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.Comparator;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.regex.Pattern;
import java.util.stream.Collectors;

/** Velocity side of Felis: /link, /felis, /invite and routing; routing needs online mode, and a root-domain or mode=routing. */
@Plugin(
        id = "felis-link",
        name = "Felis Velocity",
        version = "0.1.0",
        description = "In-game /link plus domain-autostart routing: recognizes server subdomains, "
                + "registers backends, wakes sleeping servers and holds players until ready.",
        authors = {"Felis"}
)
public final class FelisVelocityPlugin {
    private static final Duration REGISTRATION_REFRESH = Duration.ofSeconds(15);
    private static final String SERVER_LIST_FILE = "last-servers.json"; // fallback when felis-api is down at startup
    private static final Duration WAIT_POLL = Duration.ofSeconds(2);
    private static final Duration INVITE_TTL = Duration.ofSeconds(120);
    private static final Duration INVITE_COOLDOWN = Duration.ofSeconds(30); // per sender, below the TTL
    private static final int API_THREADS = 8; // felis-api calls in flight
    private static final int API_QUEUE = 64; // calls waiting; further ones are refused
    private static final Duration OP_CONFIRM_TTL = Duration.ofMinutes(5);
    private static final long BUSY_LOG_INTERVAL_MILLIS = 60_000L;
    private static final Duration STATS_INTERVAL = Duration.ofMinutes(10); // one health line per window
    private static final long REFRESH_OUTAGE_REPEAT_MILLIS = 5 * 60_000L; // reminder interval while refresh keeps failing

    private final ProxyServer proxy;
    private final Logger logger;
    private final Path dataDirectory;
    private final InviteBook invites = new InviteBook(INVITE_TTL.toMillis(), INVITE_COOLDOWN.toMillis());
    // Per player: burst of 5, then one command every 5 s; each acting command is a felis-api call.
    private final FrameBudget commandBudget = new FrameBudget(5, 0.2, MonotonicClock::millis);
    private final OpConfirmations opConfirmations =
            new OpConfirmations(OP_CONFIRM_TTL.toMillis(), MonotonicClock::millis);
    private final BoundedExecutor apiCalls;
    private final AtomicLong lastBusyLog = new AtomicLong(-BUSY_LOG_INTERVAL_MILLIS);
    private final ProxyStats stats = new ProxyStats();
    private final OutageTracker refreshOutage =
            new OutageTracker(REFRESH_OUTAGE_REPEAT_MILLIS, MonotonicClock::millis);
    private final MenuHint menuHint = new MenuHint(name -> hasLobby() && isUserServer(name));

    private volatile EntryPolicy entryPolicy = EntryPolicy.legacy();
    private volatile ModTags modTags = ModTags.NONE;
    private FelisVelocityConfig config;
    private FelisApiClient apiClient;
    private ServerRegistry registry;
    private ServerListSource serverList;
    private WaitingRouter router;
    private boolean onlineMode;
    private boolean routingActive;

    @Inject
    public FelisVelocityPlugin(ProxyServer proxy, Logger logger, @DataDirectory Path dataDirectory) {
        this.proxy = proxy;
        this.logger = logger;
        this.dataDirectory = dataDirectory;
        this.apiCalls = new BoundedExecutor("felis-api", API_THREADS, API_QUEUE,
                t -> logger.error("Felis: a felis-api task failed", t));
    }

    @Subscribe
    public void onProxyInitialize(ProxyInitializeEvent event) {
        try {
            this.config = FelisVelocityConfig.load(dataDirectory.resolve("felis-link.properties"),
                    msg -> logger.info("Felis: {}", msg));
        } catch (Exception e) {
            logger.error("Felis disabled: {}", e.getMessage());
            return;
        }
        registerFelisCommand();

        warnIfBungeeChannelOpen();

        this.onlineMode = proxy.getConfiguration().isOnlineMode();
        if (!onlineMode) {
            logger.error("Felis routing and /link DISABLED: the proxy is in offline mode (online-mode=false). "
                    + "Domain autostart, the allowlist and /link trust verified UUIDs; refusing to operate on "
                    + "spoofable identities. Set online-mode=true to enable Felis.");
            return;
        }
        this.apiClient = new FelisApiClient(config.linkConfig());
        registerLinkCommand();
        if (config.nano()) {
            logger.info("Felis-nano: sign-in only — /link and /felis web op approve are registered; "
                    + "this proxy keeps its own servers and routing.");
            return;
        }
        if (config.signInOnly()) {
            logger.warn("Felis routing DISABLED: no root-domain is configured, so this proxy keeps its own servers and "
                    + "routing. /link and /felis web op approve are registered. To route joins, set root-domain in "
                    + "felis-link.properties (or {}); on an install without a domain, set mode={} (or {}={}).",
                    FelisVelocityConfig.ENV_ROOT_DOMAIN, FelisVelocityConfig.MODE_ROUTING,
                    FelisVelocityConfig.ENV_MODE, FelisVelocityConfig.MODE_ROUTING);
            return;
        }
        registerInviteCommand();
        BackendProtocols protocols = BackendProtocols.of(proxy, logger);
        this.registry = new ServerRegistry(proxy, logger, protocols, config.rootDomain());
        this.serverList = new ServerListSource(apiClient::listServers, dataDirectory.resolve(SERVER_LIST_FILE));
        this.router = new WaitingRouter(proxy, logger, apiClient, registry, this,
                config.loginServer(), config.lobbyServer());
        try {
            BackendLogins.install(proxy, this, registry::view, protocols::spokenBy,
                    new Spaces(config.loginServer(), config.lobbyServer(), () -> modTags), router::reconnect);
            UnsignedKey.install(proxy);
        } catch (ReflectiveOperationException | LinkageError | RuntimeException e) {
            logger.error("Felis: this Velocity build differs from the supported one, so it cannot sign players in to "
                    + "every server.", e);
        }
        openTunnelEntry(System.getenv(FelisVelocityConfig.ENV_TUNNEL_PORT));
        MotdResponder motd = new MotdResponder(registry, () -> entryPolicy, config.loginServer(), config.lobbyServer());
        proxy.getEventManager().register(this, router);
        proxy.getEventManager().register(this, motd);
        proxy.getEventManager().register(this, menuHint);

        ControlChannel control = new ControlChannel(proxy, logger, apiClient, router, registry, this,
                config.loginServer(), config.lobbyServer());
        control.register();
        proxy.getEventManager().register(this, control);

        refreshRegistrations();
        refreshModTags();
        repeating(REGISTRATION_REFRESH, this::refreshRegistrations);
        repeating(REGISTRATION_REFRESH, this::refreshModTags);
        repeating(WAIT_POLL, router::tick);
        repeating(STATS_INTERVAL, this::logStats);

        if (yieldServerCommand(proxy.getCommandManager(), proxy.getPluginManager())) {
            logger.info("Felis: Velocity's /server removed; /server now reaches the backend "
                    + "(the lobby's menu, or a server's own command).");
        }

        this.routingActive = true;
        logger.info("Felis routing ready: rootDomain={}, login={}, lobby={}. /link, /felis and /invite registered.",
                config.rootDomain(), config.loginServer(), config.lobbyServer());
    }

    private void openTunnelEntry(String port) {
        if (port == null || port.isBlank()) {
            return;
        }
        try {
            TunnelEntry.open(proxy, Integer.parseInt(port.trim()));
        } catch (ReflectiveOperationException | LinkageError | RuntimeException e) {
            logger.error("Felis: port {} for the tunnels of the platform's programs could not be opened, so no player "
                    + "joins through one.", port, e);
        }
    }

    /** Unregisters Velocity's built-in /server (it shadows the backend's) unless another plugin owns it. */
    static boolean yieldServerCommand(CommandManager commands, PluginManager plugins) {
        CommandMeta meta = commands.getCommandMeta("server");
        if (meta == null) {
            return false;
        }
        // built-ins belong to the "velocity" virtual plugin, or to no plugin on older proxies
        Object owner = meta.getPlugin();
        boolean builtin = owner == null || plugins.fromInstance(owner)
                .map(c -> "velocity".equals(c.getDescription().getId()))
                .orElse(false);
        if (!builtin) {
            return false;
        }
        commands.unregister("server");
        return true;
    }

    @Subscribe
    public void onDisconnect(DisconnectEvent event) {
        if (WaitingRouter.replaced(proxy, event.getPlayer())) {
            return;
        }
        commandBudget.forget(event.getPlayer().getUniqueId());
        opConfirmations.forget(event.getPlayer().getUniqueId());
        menuHint.forget(event.getPlayer().getUniqueId());
    }

    @Subscribe
    public void onProxyShutdown(ProxyShutdownEvent event) {
        apiCalls.shutdown();
    }

    private boolean withinBudget(Player player) {
        if (commandBudget.tryTake(player.getUniqueId())) {
            return true;
        }
        player.sendMessage(Component.text(
                zh(player) ? "操作太频繁了，请过几秒再试。" : "Slow down — try again in a few seconds.",
                NamedTextColor.YELLOW));
        return false;
    }

    /** Runs a felis-api task off the proxy thread; returns false without running it when the pool and queue are full. */
    boolean async(Runnable task) {
        if (apiCalls.submit(task)) {
            return true;
        }
        stats.count(ProxyStats.Event.POOL_REFUSED);
        long now = MonotonicClock.millis();
        long last = lastBusyLog.get();
        if (now - last >= BUSY_LOG_INTERVAL_MILLIS && lastBusyLog.compareAndSet(last, now)) {
            logger.warn("Felis: felis-api is not keeping up ({} calls running, {} waiting); refusing new calls "
                    + "until the queue drains.", apiCalls.running(), apiCalls.waiting());
        }
        return false;
    }

    ProxyStats stats() {
        return stats;
    }

    private void logStats() {
        logger.info(ProxyStats.line(STATS_INTERVAL.toMinutes(), apiClient.stats().window(), stats.window(),
                router.waitingCount()));
    }

    /** Like {@link #async(Runnable)}, telling the player at once when refused. */
    boolean async(Player player, Runnable task) {
        if (async(task)) {
            return true;
        }
        player.sendMessage(Component.text(
                zh(player) ? "服务器现在很忙，请过一会儿再试。"
                           : "The network is busy right now — try again in a moment.",
                NamedTextColor.YELLOW));
        return false;
    }

    private void repeating(Duration interval, Runnable task) {
        proxy.getScheduler().buildTask(this, new SkipIfRunning(task)).delay(interval).repeat(interval).schedule();
    }

    /** Warns when {@code bungeecord:main} is open: any user backend could then kick or move any player. */
    private void warnIfBungeeChannelOpen() {
        Object cfg = proxy.getConfiguration();
        Boolean open;
        try {
            open = (Boolean) cfg.getClass().getMethod("isBungeePluginChannelEnabled").invoke(cfg);
        } catch (ReflectiveOperationException | ClassCastException | SecurityException e) {
            open = null;
        }
        if (Boolean.FALSE.equals(open)) {
            return;
        }
        logger.error("Felis: the BungeeCord plugin-message channel is {}. Every user backend can then kick or "
                        + "move any player on the network. Set 'bungee-plugin-message-channel = false' under "
                        + "[advanced] in velocity.toml (re-running the installer writes it) and restart.",
                open == null ? "in an unknown state" : "ENABLED");
    }

    private void refreshModTags() {
        try {
            modTags = apiClient.modTags(modTags);
        } catch (LinkException error) {
            logger.warn("Felis: reading the tags of the servers' mods failed; keeping the last ones: {}", error.getMessage());
        }
    }

    private void refreshRegistrations() {
        if (router != null) {
            router.pruneLinks();
            try {
                entryPolicy = apiClient.entryPolicy();
                router.setEntryPolicy(entryPolicy);
            } catch (LinkException error) {
                logger.warn("Felis: entry policy refresh failed; retaining the last policy: {}", error.getMessage());
            }
        }
        ServerListSource.Result r = serverList.next();
        if (r.servers != null) {
            registry.refresh(r.servers);
        }
        if (r.failure == null) {
            if (refreshOutage.success() == OutageTracker.Report.RECOVERED) {
                logger.info("Felis: server list refresh recovered after {} failed attempts over {} s.",
                        refreshOutage.lastOutageFailures(), refreshOutage.lastOutageMillis() / 1000);
            }
        } else {
            stats.count(ProxyStats.Event.REFRESH_FAILED);
            OutageTracker.Report report = refreshOutage.failure();
            if (r.restored) {
                logger.warn("Felis: felis-api is unreachable at startup (status={}): {}; routing to the {} backends "
                                + "in the saved server list until it answers.",
                        r.failure.statusCode(), r.failure.getMessage(), r.servers.size());
            } else if (report == OutageTracker.Report.DOWN) {
                // a transient failure must not deregister live backends
                logger.warn("Felis: server list refresh failed (status={}): {}; keeping current registrations. "
                                + "Repeats are summarized every {} min until it recovers.",
                        r.failure.statusCode(), r.failure.getMessage(), REFRESH_OUTAGE_REPEAT_MILLIS / 60_000L);
            } else if (report == OutageTracker.Report.STILL_DOWN) {
                logger.warn("Felis: server list refresh still failing: {} failed attempts over {} s, last (status={}): {}; "
                                + "keeping current registrations.",
                        refreshOutage.failures(), refreshOutage.downForMillis() / 1000,
                        r.failure.statusCode(), r.failure.getMessage());
            }
        }
        if (r.fileError != null) {
            logger.warn("Felis: saved server list {}: {}", r.failure == null ? "not written" : "not usable",
                    r.fileError.toString());
        }
    }

    private void registerLinkCommand() {
        CommandManager commands = proxy.getCommandManager();
        LiteralCommandNode<CommandSource> node = BrigadierCommand.literalArgumentBuilder("link")
                .executes(ctx -> {
                    CommandSource source = ctx.getSource();
                    if (!(source instanceof Player)) {
                        source.sendMessage(Component.text("/link can only be run by a player.", NamedTextColor.RED));
                        return Command.SINGLE_SUCCESS;
                    }
                    requestAndReply((Player) source);
                    return Command.SINGLE_SUCCESS;
                })
                .build();
        CommandMeta meta = commands.metaBuilder("link").plugin(this).build();
        commands.register(meta, new BrigadierCommand(node));
    }

    private void requestAndReply(Player player) {
        if (!withinBudget(player)) {
            return;
        }
        boolean zh = zh(player);
        player.sendMessage(Component.text(
                zh ? "正在获取绑定码……" : "Requesting a link code…", NamedTextColor.GRAY));
        async(player, () -> {
            try {
                LinkCode code = apiClient.requestLinkCode(player.getUniqueId());
                for (Component line : LinkCodeCard.lines(code.code(), code.panelUrl(), zh)) {
                    player.sendMessage(line);
                }
            } catch (LinkException e) {
                logger.warn("link code request failed for {} (status={}, code={}): {}",
                        player.getUniqueId(), e.statusCode(), e.errorCode(), e.getMessage());
                player.sendMessage(Component.text(
                        zh ? "现在无法获取绑定码，请稍后再试。"
                           : "Couldn't get a link code right now. Please try again in a moment.",
                        NamedTextColor.RED));
            }
        });
    }

    /** Url-safe charset for an op-login code, so path-dangerous input is refused before it enters a request path. */
    private static final Pattern OP_LOGIN_CODE = Pattern.compile("^[A-Za-z0-9_-]{1,128}$");

    private void registerFelisCommand() {
        CommandManager commands = proxy.getCommandManager();
        LiteralArgumentBuilder<CommandSource> root = BrigadierCommand.literalArgumentBuilder("felis")
                .executes(ctx -> {
                    sendSummary(ctx.getSource());
                    return Command.SINGLE_SUCCESS;
                })
                .then(BrigadierCommand.literalArgumentBuilder("help")
                        .executes(ctx -> {
                            sendHelp(ctx.getSource());
                            return Command.SINGLE_SUCCESS;
                        }))
                .then(BrigadierCommand.literalArgumentBuilder("web")
                        .executes(ctx -> {
                            sendWebInfo(ctx.getSource());
                            return Command.SINGLE_SUCCESS;
                        })
                        .then(BrigadierCommand.literalArgumentBuilder("op")
                                .executes(ctx -> {
                                    sendWebOpInfo(ctx.getSource());
                                    return Command.SINGLE_SUCCESS;
                                })
                                .then(BrigadierCommand.literalArgumentBuilder("approve")
                                        .then(BrigadierCommand.requiredArgumentBuilder("code", StringArgumentType.word())
                                                .executes(ctx -> {
                                                    doOpShow(ctx.getSource(), StringArgumentType.getString(ctx, "code"));
                                                    return Command.SINGLE_SUCCESS;
                                                })
                                                .then(BrigadierCommand.requiredArgumentBuilder("account", StringArgumentType.word())
                                                        .executes(ctx -> {
                                                            doOpShow(ctx.getSource(), StringArgumentType.getString(ctx, "code"));
                                                            return Command.SINGLE_SUCCESS;
                                                        })
                                                        .then(BrigadierCommand.requiredArgumentBuilder("number", StringArgumentType.word())
                                                                .executes(ctx -> {
                                                                    doOpApprove(ctx.getSource(),
                                                                            StringArgumentType.getString(ctx, "code"),
                                                                            StringArgumentType.getString(ctx, "account"),
                                                                            StringArgumentType.getString(ctx, "number"));
                                                                    return Command.SINGLE_SUCCESS;
                                                                })))))));
        if (!config.signInOnly()) {
            root.then(BrigadierCommand.literalArgumentBuilder("server")
                            .executes(ctx -> {
                                sendServerList(ctx.getSource());
                                return Command.SINGLE_SUCCESS;
                            }))
                    .then(BrigadierCommand.literalArgumentBuilder("lobby")
                            .executes(ctx -> {
                                doLobby(ctx.getSource());
                                return Command.SINGLE_SUCCESS;
                            }))
                    .then(BrigadierCommand.literalArgumentBuilder("go")
                            .then(BrigadierCommand.requiredArgumentBuilder("server", StringArgumentType.greedyString())
                                    .suggests((ctx, builder) -> suggestServers(ctx.getSource(), builder))
                                    .executes(ctx -> {
                                        doGo(ctx.getSource(), StringArgumentType.getString(ctx, "server"));
                                        return Command.SINGLE_SUCCESS;
                                    })))
                    .then(BrigadierCommand.literalArgumentBuilder("claim")
                            .executes(ctx -> {
                                doClaim(ctx.getSource());
                                return Command.SINGLE_SUCCESS;
                            }))
                    .then(BrigadierCommand.literalArgumentBuilder("migrate")
                            .executes(ctx -> {
                                doMigrate(ctx.getSource());
                                return Command.SINGLE_SUCCESS;
                            }));
        }
        LiteralCommandNode<CommandSource> node = root.build();
        CommandMeta meta = commands.metaBuilder("felis").plugin(this).build();
        commands.register(meta, new BrigadierCommand(node));
    }

    private Player requirePlayer(CommandSource source) {
        if (source instanceof Player) {
            return (Player) source;
        }
        source.sendMessage(Component.text("That command can only be run in-game by a player.", NamedTextColor.RED));
        return null;
    }

    // Fails closed: a player on no backend yet, or still signing in on the login server, is refused.
    private boolean ensureOutOfLimbo(Player player) {
        boolean zh = zh(player);
        Optional<ServerConnection> current = player.getCurrentServer();
        if (current.isEmpty()) {
            player.sendMessage(Component.text(
                    zh ? "请稍候——完成连接后再使用 /felis。"
                       : "Hold on — finish connecting before using /felis.", NamedTextColor.YELLOW));
            return false;
        }
        if (signingIn(player, current.get())) {
            player.sendMessage(Component.text(
                    zh ? "请先完成登录——登录区内无法使用 /felis。"
                       : "Finish signing in first — /felis isn't available from the login area.",
                    NamedTextColor.YELLOW));
            return false;
        }
        return true;
    }

    private boolean signingIn(Player player, ServerConnection current) {
        boolean waiting = router != null && router.isWaiting(player.getUniqueId()); // admitted, only parked there
        return !config.signInOnly() && !waiting
                && config.loginServer().equalsIgnoreCase(current.getServerInfo().getName());
    }

    private boolean admitted(Player player) {
        return player.getCurrentServer().filter(on -> !signingIn(player, on)).isPresent();
    }

    private boolean gateInfo(CommandSource source) {
        return !(source instanceof Player) || ensureOutOfLimbo((Player) source);
    }

    private void sendSummary(CommandSource source) {
        if (!gateInfo(source)) {
            return;
        }
        boolean zh = zh(source);
        source.sendMessage(Component.text("Felis proxy", NamedTextColor.AQUA));
        source.sendMessage(field("online-mode", String.valueOf(onlineMode)));
        if (config.signInOnly() && onlineMode) {
            source.sendMessage(Component.text(
                    zh ? "  Felis 只负责登录，服务器与路由由本代理自行管理"
                       : "  Felis handles sign-in only; this proxy keeps its own servers and routing",
                    NamedTextColor.GRAY));
            source.sendMessage(Component.text(
                    zh ? "  /felis help 查看命令" : "  /felis help for commands", NamedTextColor.GRAY));
            return;
        }
        if (!routingActive) {
            source.sendMessage(Component.text(
                    zh ? (onlineMode ? "  routing: 未就绪，见代理日志" : "  routing: 已禁用（离线模式）")
                       : (onlineMode ? "  routing: not ready; see the proxy log" : "  routing: disabled (offline mode)"),
                    NamedTextColor.YELLOW));
            source.sendMessage(Component.text(
                    zh ? "  /felis help 查看命令" : "  /felis help for commands", NamedTextColor.GRAY));
            return;
        }
        source.sendMessage(field("root-domain",
                config.rootDomain() != null ? config.rootDomain() : (zh ? "未设置" : "not set")));
        source.sendMessage(field("login", config.loginServer()));
        source.sendMessage(field("lobby", config.lobbyServer()));
        source.sendMessage(field("servers", String.valueOf(registry.all().size())));
        if (!(source instanceof Player)) {
            source.sendMessage(field("felis-api", apiClient.stats().total().summary()));
            source.sendMessage(field("waiting", String.valueOf(router.waitingCount())));
            StringBuilder failures = new StringBuilder();
            for (ProxyStats.Event e : ProxyStats.Event.values()) {
                failures.append(failures.length() == 0 ? "" : ", ").append(e.label).append('=').append(stats.total(e));
            }
            source.sendMessage(field("since start", failures.toString()));
        }
        source.sendMessage(Component.text(
                zh ? "  /felis help 查看命令" : "  /felis help for commands", NamedTextColor.GRAY));
    }

    private void sendHelp(CommandSource source) {
        boolean zh = zh(source);
        source.sendMessage(Component.text(zh ? "Felis 命令" : "Felis commands", NamedTextColor.AQUA));
        helpLine(source, "/link", zh ? "把游戏账号绑定到 Felis 面板账户" : "link your game account to a Felis panel account");
        if (config.signInOnly()) {
            helpLine(source, "/felis", zh ? "代理状态" : "proxy status");
        } else {
            sendRoutingHelp(source, zh);
        }
        helpLine(source, "/felis web",
                zh ? "Felis 面板地址" : "Felis panel addresses");
        helpLine(source, "/felis web op approve <code>",
                zh ? "查看并批准待处理的管理员登录（仅管理员）"
                   : "review and approve a pending operator sign-in (administrators only)");
    }

    private void sendRoutingHelp(CommandSource source, boolean zh) {
        helpLine(source, "/invite <player>",
                zh ? "邀请一名在线玩家来你所在的服务器" : "invite an online player to the server you're on");
        helpLine(source, "/felis",
                zh ? "代理与路由状态" : "proxy and routing status");
        helpLine(source, "/felis server",
                zh ? "此代理已知的 felis 服务器" : "the felis servers this proxy knows");
        helpLine(source, "/felis go <server>",
                zh ? "启动服务器并在就绪后把你传送过去" : "start a server and move you in when it's ready");
        if (hasLobby()) {
            helpLine(source, "/felis lobby",
                    zh ? "回到大厅" : "back to the lobby");
            helpLine(source, "/menu",
                    zh ? "在大厅中打开服务器菜单" : "open the server menu in the lobby");
        }
        helpLine(source, "/felis claim",
                zh ? "认领你所在的服务器（仅社区托管模式）"
                   : "take ownership of the server you're on (community mode only)");
        helpLine(source, "/felis migrate",
                zh ? "把你的服务器迁移到另一个账户" : "move your servers to another account");
    }

    private boolean hasLobby() {
        return router != null && !config.lobbyServer().isEmpty() && entryPolicy.useLobby();
    }

    private void sendServerList(CommandSource source) {
        if (!gateInfo(source)) {
            return;
        }
        boolean zh = zh(source);
        if (!routingActive) {
            source.sendMessage(routingDisabled(zh));
            return;
        }
        List<ServerView> servers = registry.all().stream()
                .filter(v -> !isSystemServer(v.name()))
                .toList();
        if (servers.isEmpty()) {
            source.sendMessage(Component.text(
                    zh ? "暂无已知的 felis 服务器。" : "No felis servers known yet.", NamedTextColor.GRAY));
            return;
        }
        source.sendMessage(Component.text(zh ? "Felis 服务器：" : "Felis servers:", NamedTextColor.AQUA));
        HoverEvent<Component> tip = HoverEvent.showText(Component.text(
                zh ? "点击前往；未运行时会先启动" : "Click to go there; it is started first if it isn't running"));
        for (ServerView v : servers) {
            source.sendMessage(Component.text("  " + v.label() + " ", NamedTextColor.WHITE)
                    .append(Component.text("[" + state(v, zh) + "]",
                            v.ready() ? NamedTextColor.GREEN : NamedTextColor.GRAY))
                    .clickEvent(ClickEvent.runCommand("/felis go " + v.name()))
                    .hoverEvent(tip));
        }
        source.sendMessage(Component.text(
                zh ? "用 /felis go <名称> 加入。没有运行的服务器，在你有权限时会先启动。"
                   : "Join one with /felis go <name>. A server that isn't running is started first if you're allowed to start it.",
                NamedTextColor.GRAY));
    }

    // A running server the proxy cannot route to yet is still starting for the player.
    private static String state(ServerView v, boolean zh) {
        if (v.ready()) {
            return ServerText.phase("Running", zh);
        }
        return ServerText.phase("Running".equals(v.phase()) ? "Starting" : v.phase(), zh);
    }

    private CompletableFuture<Suggestions> suggestServers(CommandSource source, SuggestionsBuilder builder) {
        if (!routingActive || source instanceof Player player && !admitted(player)) {
            return builder.buildFuture();
        }
        String typed = builder.getRemaining().toLowerCase(Locale.ROOT);
        for (ServerView v : registry.all()) {
            boolean matches = v.name().startsWith(typed) || v.title().toLowerCase(Locale.ROOT).startsWith(typed);
            if (matches && !isSystemServer(v.name())) {
                builder.suggest(v.name(), VelocityBrigadierMessage.tooltip(Component.text(v.label())));
            }
        }
        return builder.buildFuture();
    }

    private void doGo(CommandSource source, String serverArg) {
        Player player = requirePlayer(source);
        if (player != null) {
            go(player, serverArg, () -> withinBudget(player));
        }
    }

    /** Returns false when a guard refused (and told the player). */
    private boolean go(Player player, String serverArg, BooleanSupplier budget) {
        if (!ensureOutOfLimbo(player)) {
            return false;
        }
        boolean zh = zh(player);
        if (!routingActive) {
            player.sendMessage(routingDisabled(zh));
            return false;
        }
        String target = serverArg.trim();
        if (target.equalsIgnoreCase(config.lobbyServer())) {
            // the lobby is a system server, so the lookup below would not find it
            router.toLobby(player);
            return true;
        }
        List<ServerView> matches = named(target);
        if (matches.isEmpty()) {
            player.sendMessage(Component.text(
                    zh ? "没有名为「" + target + "」的 felis 服务器。试试 /felis server。"
                       : "No felis server named « " + target + " ». Try /felis server.", NamedTextColor.YELLOW));
            return false;
        }
        String name = matches.get(0).name();
        if (matches.size() > 1) {
            String ids = matches.stream().map(ServerView::name).collect(Collectors.joining(zh ? "、" : ", "));
            player.sendMessage(Component.text(
                    zh ? "有多台服务器叫「" + target + "」：" + ids + "。请输入标识，例如 /felis go " + name + "。"
                       : "Several servers are called « " + target + " »: " + ids
                         + ". Use the ID, for example /felis go " + name + ".", NamedTextColor.YELLOW));
            return false;
        }
        if (router.alreadyOn(player, name)) {
            return false;
        }
        if (!budget.getAsBoolean()) {
            return false;
        }
        router.enqueueFromCommand(player, name);
        return true;
    }

    /** Returns the user server with this ID, or else every one with this display name. */
    private List<ServerView> named(String text) {
        List<ServerView> found = registry.all().stream()
                .filter(v -> !isSystemServer(v.name()) && v.named(text))
                .sorted(Comparator.comparing(ServerView::name))
                .toList();
        List<ServerView> byId = found.stream().filter(v -> v.name().equalsIgnoreCase(text)).toList();
        return byId.isEmpty() ? found : byId;
    }

    private void doLobby(CommandSource source) {
        Player player = requirePlayer(source);
        if (player == null || !ensureOutOfLimbo(player)) {
            return;
        }
        if (!routingActive) {
            player.sendMessage(routingDisabled(zh(player)));
            return;
        }
        router.toLobby(player);
    }

    private void doClaim(CommandSource source) {
        Player player = requirePlayer(source);
        if (player == null || !ensureOutOfLimbo(player)) {
            return;
        }
        boolean zh = zh(player);
        if (!routingActive) {
            player.sendMessage(routingDisabled(zh));
            return;
        }
        Optional<ServerConnection> current = player.getCurrentServer();
        if (current.isEmpty()) {
            player.sendMessage(Component.text(
                    zh ? "请先加入一个服务器再认领。" : "Join a server before claiming it.",
                    NamedTextColor.YELLOW));
            return;
        }
        String name = current.get().getServerInfo().getName();
        if (isSystemServer(name) || !registry.isManaged(name)) {
            player.sendMessage(Component.text(
                    zh ? "「" + name + "」不是可认领的 felis 服务器。"
                       : "« " + name + " » isn't a claimable felis server.", NamedTextColor.YELLOW));
            return;
        }
        if (!withinBudget(player)) {
            return;
        }
        UUID uuid = player.getUniqueId();
        String label = registry.label(name);
        player.sendMessage(Component.text(
                zh ? "正在认领「" + label + "」……" : "Claiming « " + label + " »…", NamedTextColor.GRAY));
        async(player, () -> {
            try {
                apiClient.claim(name, uuid);
                player.sendMessage(Component.text(
                        zh ? "你现在拥有「" + label + "」了。" : "You now own « " + label + " ».",
                        NamedTextColor.GREEN));
            } catch (LinkException e) {
                player.sendMessage(Component.text(claimError(e, label, zh), NamedTextColor.RED));
            }
        });
    }

    // Opens the migration only; the player finishes it in the panel.
    private void doMigrate(CommandSource source) {
        Player player = requirePlayer(source);
        if (player == null || !ensureOutOfLimbo(player)) {
            return;
        }
        boolean zh = zh(player);
        if (!routingActive) {
            player.sendMessage(routingDisabled(zh));
            return;
        }
        if (!withinBudget(player)) {
            return;
        }
        UUID uuid = player.getUniqueId();
        String who = player.getUsername();
        player.sendMessage(Component.text(
                zh ? "正在发起账户迁移……" : "Starting account migration…", NamedTextColor.GRAY));
        async(player, () -> {
            try {
                apiClient.migrateStart(uuid);
                String panelUrl = consoleUrls().panel();
                player.sendMessage(Component.text(
                        zh ? "迁移已发起——请在 Felis 面板中完成："
                           : "Migration started — finish it in the Felis panel:", NamedTextColor.GREEN));
                player.sendMessage(Component.text("  ").append(panelUrl == null
                        ? Component.text(zh ? "Felis 面板 → 账户" : "Felis panel → Account", NamedTextColor.WHITE)
                        : LinkCodeCard.link(panelUrl + "/account", zh)));
                player.sendMessage(Component.text(
                        zh ? "你需要确认身份、指定接收服务器的账户，然后获得一个转移码。"
                           : "You'll confirm it's you, name the account to receive your servers, then get a transfer code.",
                        NamedTextColor.GRAY));
                logger.info("Felis: account migration started in-game by {} ({})", who, uuid);
            } catch (LinkException e) {
                player.sendMessage(Component.text(migrateError(e, zh), NamedTextColor.RED));
            }
        });
    }

    // consoleUrls prefers felis-api's addresses, which follow the access method, and fills gaps from this proxy's file.
    private ConsoleUrls consoleUrls() {
        ConsoleUrls file = new ConsoleUrls(config.panelUrl(), config.adminUrl());
        if (apiClient == null) {
            return file;
        }
        try {
            return apiClient.consoleUrls().orElse(file);
        } catch (LinkException e) {
            return file;
        }
    }

    /** withConsoleUrls asks felis-api off the proxy thread, or uses this proxy's file when the pool is full. */
    private void withConsoleUrls(Consumer<ConsoleUrls> show) {
        if (!async(() -> show.accept(consoleUrls()))) {
            show.accept(new ConsoleUrls(config.panelUrl(), config.adminUrl()));
        }
    }

    private void sendWebInfo(CommandSource source) {
        if (gateInfo(source)) {
            withConsoleUrls(urls -> showWebInfo(source, urls));
        }
    }

    private void showWebInfo(CommandSource source, ConsoleUrls urls) {
        boolean zh = zh(source);
        String panelUrl = urls.panel();
        String adminUrl = urls.admin();
        if (panelUrl == null && adminUrl == null) {
            source.sendMessage(Component.text(
                    zh ? "此代理未配置 Felis 面板地址。"
                       : "No Felis panel address is configured on this proxy.", NamedTextColor.YELLOW));
            return;
        }
        source.sendMessage(Component.text(
                zh ? "Felis 面板地址" : "Felis panel addresses", NamedTextColor.AQUA));
        if (panelUrl != null) {
            source.sendMessage(field(zh ? "玩家" : "players", LinkCodeCard.link(panelUrl, zh)));
        }
        if (adminUrl != null) {
            source.sendMessage(field(zh ? "管理员" : "operators", LinkCodeCard.link(adminUrl, zh)));
        }
        source.sendMessage(Component.text(
                zh ? "  管理员：/felis web op approve <code> 查看并批准待处理的登录"
                   : "  operators: /felis web op approve <code> reviews a pending sign-in",
                NamedTextColor.GRAY));
    }

    private void sendWebOpInfo(CommandSource source) {
        if (gateInfo(source)) {
            withConsoleUrls(urls -> showWebOpInfo(source, urls.admin()));
        }
    }

    private void showWebOpInfo(CommandSource source, String adminUrl) {
        boolean zh = zh(source);
        String site = adminUrl != null ? adminUrl : (zh ? "管理控制台" : "the admin console");
        source.sendMessage(Component.text(
                zh ? "管理员登录" : "Operator sign-in", NamedTextColor.AQUA));
        source.sendMessage(Component.text(
                zh ? "管理员在 " + site + " 登录时会显示一个批准码。运行"
                   : "An operator signing in at " + site + " shows an approval code. Run",
                NamedTextColor.GRAY));
        source.sendMessage(Component.text("  /felis web op approve <code>", NamedTextColor.WHITE));
        source.sendMessage(Component.text(
                zh ? "查看这是谁的登录，再输入其账户名和显示的确认码即可批准——你必须是已绑定并在线的管理员。"
                   : "to see whose sign-in it is, then add their account name and the number shown to approve it"
                     + " — you must be an online, linked administrator.",
                NamedTextColor.GRAY));
    }

    /** Returns the player who may ask about this sign-in, or null once a guard has refused and told them. */
    private Player opApprover(CommandSource source, String code) {
        Player player = requirePlayer(source);
        if (player == null || !ensureOutOfLimbo(player)) {
            return null;
        }
        boolean zh = zh(player);
        if (!onlineMode) {
            player.sendMessage(routingDisabled(zh));
            return null;
        }
        if (!OP_LOGIN_CODE.matcher(code).matches()) {
            player.sendMessage(Component.text(
                    zh ? "这不像一个有效的批准码。" : "That doesn't look like a valid approval code.",
                    NamedTextColor.RED));
            return null;
        }
        return withinBudget(player) ? player : null;
    }

    private void doOpShow(CommandSource source, String code) {
        Player player = opApprover(source, code);
        if (player == null) {
            return;
        }
        boolean zh = zh(player);
        UUID approver = player.getUniqueId();
        async(player, () -> {
            try {
                OpLoginView req = apiClient.opLoginShow(code, approver);
                long age = req.createdAt() == null ? -1
                        : Math.max(0, Duration.between(req.createdAt(), Instant.now()).getSeconds());
                String number = opConfirmations.issue(approver, code);
                for (Component line : OpApprovalCard.lines(req, code, number, zh, age)) {
                    player.sendMessage(line);
                }
            } catch (LinkException e) {
                player.sendMessage(Component.text(opApproveError(e, code, zh), NamedTextColor.RED));
            }
        });
    }

    // felis-api refuses an account name that is not that request's account.
    private void doOpApprove(CommandSource source, String code, String account, String number) {
        Player player = opApprover(source, code);
        if (player == null) {
            return;
        }
        boolean zh = zh(player);
        UUID approver = player.getUniqueId();
        String who = player.getUsername();
        if (!opConfirmations.redeem(approver, code, number)) {
            player.sendMessage(Component.text(
                    zh ? "确认码无效或已过期。请运行 " + OpApprovalCard.APPROVE_COMMAND + " " + code + " 重新查看该登录，确认码每次只能使用一次。"
                       : "That confirmation number is wrong or has expired. Run " + OpApprovalCard.APPROVE_COMMAND + " " + code
                         + " to review the sign-in again; each number works once.",
                    NamedTextColor.RED));
            return;
        }
        player.sendMessage(Component.text(
                zh ? "正在批准管理员登录……" : "Approving operator sign-in…", NamedTextColor.GRAY));
        async(player, () -> {
            try {
                OpLoginView done = apiClient.opLoginApprove(code, approver, account);
                player.sendMessage(Component.text(
                        zh ? "已批准 " + done.username() + "（" + done.email() + "）的登录——对方现在可以完成登录了。"
                           : "Approved " + done.username() + " (" + done.email()
                             + ") — they can finish signing in now.", NamedTextColor.GREEN));
                logger.info("Felis: op-login {} for {} approved in-game by {} ({})",
                        code, done.username(), who, approver);
            } catch (LinkException e) {
                player.sendMessage(Component.text(opApproveError(e, code, zh), NamedTextColor.RED));
            }
        });
    }

    // /invite runs /felis go as the accepting player, so it grants no access the invitee lacked.

    private void registerInviteCommand() {
        CommandManager commands = proxy.getCommandManager();
        LiteralCommandNode<CommandSource> node = BrigadierCommand.literalArgumentBuilder("invite")
                .executes(ctx -> {
                    sendInviteUsage(ctx.getSource());
                    return Command.SINGLE_SUCCESS;
                })
                // the optional <server> pins a button click to the invite that drew it
                .then(BrigadierCommand.literalArgumentBuilder("accept")
                        .executes(ctx -> {
                            doInviteAnswer(ctx.getSource(), true, null);
                            return Command.SINGLE_SUCCESS;
                        })
                        .then(BrigadierCommand.requiredArgumentBuilder("server", StringArgumentType.greedyString())
                                .executes(ctx -> {
                                    doInviteAnswer(ctx.getSource(), true,
                                            StringArgumentType.getString(ctx, "server"));
                                    return Command.SINGLE_SUCCESS;
                                })))
                .then(BrigadierCommand.literalArgumentBuilder("deny")
                        .executes(ctx -> {
                            doInviteAnswer(ctx.getSource(), false, null);
                            return Command.SINGLE_SUCCESS;
                        })
                        .then(BrigadierCommand.requiredArgumentBuilder("server", StringArgumentType.greedyString())
                                .executes(ctx -> {
                                    doInviteAnswer(ctx.getSource(), false,
                                            StringArgumentType.getString(ctx, "server"));
                                    return Command.SINGLE_SUCCESS;
                                })))
                // literals match before arguments, so a player named "accept" or "deny" cannot be invited by name
                .then(BrigadierCommand.requiredArgumentBuilder("player", StringArgumentType.word())
                        .suggests((ctx, builder) -> {
                            String typed = builder.getRemaining().toLowerCase(Locale.ROOT);
                            UUID self = ctx.getSource() instanceof Player
                                    ? ((Player) ctx.getSource()).getUniqueId() : null;
                            proxy.getAllPlayers().stream()
                                    .filter(p -> !p.getUniqueId().equals(self))
                                    .map(Player::getUsername)
                                    .filter(name -> name.toLowerCase(Locale.ROOT).startsWith(typed))
                                    .forEach(builder::suggest);
                            return builder.buildFuture();
                        })
                        .executes(ctx -> {
                            doInvite(ctx.getSource(), StringArgumentType.getString(ctx, "player"));
                            return Command.SINGLE_SUCCESS;
                        }))
                .build();
        CommandMeta meta = commands.metaBuilder("invite").plugin(this).build();
        commands.register(meta, new BrigadierCommand(node));
    }

    private void sendInviteUsage(CommandSource source) {
        boolean zh = zh(source);
        source.sendMessage(Component.text(zh ? "邀请玩家" : "Invite a player", NamedTextColor.AQUA));
        helpLine(source, "/invite <player>",
                zh ? "邀请一名在线玩家来你所在的服务器" : "invite an online player to the server you're on");
        helpLine(source, "/invite accept",
                zh ? "接受待处理的邀请" : "accept your pending invite");
        helpLine(source, "/invite deny",
                zh ? "拒绝待处理的邀请" : "decline your pending invite");
    }

    private void doInvite(CommandSource source, String playerArg) {
        Player inviter = requirePlayer(source);
        if (inviter == null || !ensureOutOfLimbo(inviter)) {
            return;
        }
        boolean zh = zh(inviter);
        if (!routingActive) {
            inviter.sendMessage(routingDisabled(zh));
            return;
        }
        Optional<ServerConnection> current = inviter.getCurrentServer();
        if (current.isEmpty()
                || isSystemServer(current.get().getServerInfo().getName())
                || !registry.isManaged(current.get().getServerInfo().getName())) {
            inviter.sendMessage(Component.text(
                    zh ? "只能邀请别人来你所在的 felis 服务器——你现在不在这样的服务器上。"
                       : "You can only invite someone to a felis server you're on — you aren't on one.",
                    NamedTextColor.YELLOW));
            return;
        }
        String server = current.get().getServerInfo().getName();
        String label = registry.label(server);

        String target = playerArg.trim();
        Optional<Player> found = proxy.getPlayer(target);
        if (found.isEmpty()) {
            inviter.sendMessage(Component.text(
                    zh ? "「" + target + "」没有连接到你所用的入口：该玩家可能离线，或通过另一个入口进入。"
                       : "« " + target + " » isn't connected through your entry point. They may be offline"
                         + " or connected through another one.",
                    NamedTextColor.YELLOW));
            return;
        }
        Player invitee = found.get();
        if (invitee.getUniqueId().equals(inviter.getUniqueId())) {
            inviter.sendMessage(Component.text(
                    zh ? "你不用邀请自己。" : "You don't need to invite yourself.", NamedTextColor.GRAY));
            return;
        }
        // an invitee at the login gate could not answer the card (doInviteAnswer refuses in limbo)
        Optional<ServerConnection> theirs = invitee.getCurrentServer();
        if (theirs.isEmpty()
                || config.loginServer().equalsIgnoreCase(theirs.get().getServerInfo().getName())) {
            inviter.sendMessage(Component.text(
                    zh ? "「" + invitee.getUsername() + "」还没完成登录，现在收不了邀请。"
                       : "« " + invitee.getUsername() + " » hasn't finished signing in yet.",
                    NamedTextColor.YELLOW));
            return;
        }
        if (theirs.get().getServerInfo().getName().equalsIgnoreCase(server)) {
            inviter.sendMessage(Component.text(
                    zh ? "「" + invitee.getUsername() + "」已经在「" + label + "」上了。"
                       : "« " + invitee.getUsername() + " » is already on « " + label + " ».",
                    NamedTextColor.GRAY));
            return;
        }

        // last gate, so refused invites do not use up the cooldown
        long now = MonotonicClock.millis();
        long wait = invites.cooldownRemaining(inviter.getUniqueId(), now);
        if (wait > 0) {
            long secs = (wait + 999) / 1000; // round up
            inviter.sendMessage(Component.text(
                    zh ? "邀请发得太快了，请 " + secs + " 秒后再试。"
                       : "Too many invites — try again in " + secs + "s.",
                    NamedTextColor.YELLOW));
            return;
        }

        invites.put(invitee.getUniqueId(), inviter.getUniqueId(), server, now);
        sendInviteCard(invitee, inviter.getUsername(), server);
        inviter.sendMessage(Component.text(
                zh ? "已邀请「" + invitee.getUsername() + "」前往「" + label + "」。"
                   : "Invited « " + invitee.getUsername() + " » to « " + label + " ».",
                NamedTextColor.GREEN));
        inviter.sendMessage(accessNotice(server, zh));
    }

    /** Joining puts the invitee on the wake list only; the server's own whitelist is edited by its owner. */
    private Component accessNotice(String server, boolean zh) {
        ServerView view = registry.view(server);
        boolean wakeListed = view != null && "allowlist".equalsIgnoreCase(view.autostartPolicy());
        String label = registry.label(server);
        return Component.text(
                wakeListed
                        ? (zh ? "  提示：TA 进入后会列入「" + label + "」的唤醒名单，之后可以自行启动这台服务器。"
                                + "服务器开启了白名单时，还须由服主在面板中把 TA 加入白名单。"
                              : "  Note: once they join, they're added to « " + label + " »'s wake list and can start it"
                                + " themselves later. If the server's whitelist is on, its owner also has to add them to"
                                + " the whitelist in the panel.")
                        : (zh ? "  提示：服务器开启了白名单时，须先由服主在面板中把 TA 加入白名单。"
                              : "  Note: if the server's whitelist is on, its owner has to add them to the whitelist"
                                + " in the panel first."),
                NamedTextColor.GRAY);
    }

    private void sendInviteCard(Player invitee, String inviterName, String server) {
        InviteCard.lines(inviterName, server, registry.label(server), zh(invitee), INVITE_TTL.toSeconds())
                .forEach(invitee::sendMessage);
    }

    /** {@code fromCard} is the server the clicked card named, or null when the subcommand was typed bare. */
    private void doInviteAnswer(CommandSource source, boolean accept, String fromCard) {
        Player player = requirePlayer(source);
        if (player == null || !ensureOutOfLimbo(player)) {
            return;
        }
        boolean zh = zh(player);
        long now = MonotonicClock.millis();
        InviteBook.Invite pending = invites.peek(player.getUniqueId(), now);
        if (pending == null) {
            player.sendMessage(Component.text(
                    zh ? "你没有待处理的邀请（可能已过期）。"
                       : "You have no pending invite (it may have expired).", NamedTextColor.YELLOW));
            return;
        }
        // checked before taking: a click on a superseded card must leave the live invite alone
        if (fromCard != null && !isNamed(pending.server(), fromCard.trim())) {
            String current = registry.label(pending.server());
            player.sendMessage(Component.text(
                    zh ? "这张邀请卡已被新的邀请取代——你当前的邀请是前往「" + current + "」。"
                       : "That invite was superseded — your pending one is to « " + current + " ».",
                    NamedTextColor.YELLOW));
            return;
        }
        // checked before taking: an accept refused for its rate leaves the invite for the next click
        if (accept && !withinBudget(player)) {
            return;
        }
        // peek-then-take is not atomic; a racing newer invite is taken instead, which matches newest-wins
        InviteBook.Invite invite = invites.take(player.getUniqueId(), now);
        if (invite == null) {
            return; // answered by a racing click; that one owns the reply
        }
        if (!accept) {
            notifyInviter(invite, player.getUsername(), Answer.DECLINED);
            player.sendMessage(Component.text(
                    zh ? "已拒绝邀请。" : "Invite declined.", NamedTextColor.GRAY));
            return;
        }
        // go re-runs the other guards; the inviter is told after the handoff, not on the click
        notifyInviter(invite, player.getUsername(),
                go(player, invite.server(), () -> true) ? Answer.ACCEPTED : Answer.FAILED);
    }

    // Goes through named, so a card for one server never answers an invite to another whose display name is that ID.
    private boolean isNamed(String server, String text) {
        return server.equalsIgnoreCase(text) || named(text).stream().anyMatch(v -> v.name().equalsIgnoreCase(server));
    }

    private enum Answer { ACCEPTED, DECLINED, FAILED }

    // ACCEPTED means the transfer reached the waiting queue; a later wake failure is reported to the guest only.
    private void notifyInviter(InviteBook.Invite invite, String who, Answer answer) {
        proxy.getPlayer(invite.from()).ifPresent(p -> {
            boolean zh = zh(p);
            switch (answer) {
                case ACCEPTED -> p.sendMessage(Component.text(
                        zh ? "「" + who + "」接受了你的邀请。" : "« " + who + " » accepted your invite.",
                        NamedTextColor.GREEN));
                case DECLINED -> p.sendMessage(Component.text(
                        zh ? "「" + who + "」拒绝了你的邀请。" : "« " + who + " » declined your invite.",
                        NamedTextColor.GRAY));
                case FAILED -> p.sendMessage(Component.text(
                        zh ? "「" + who + "」接受了邀请，但没能过来。"
                           : "« " + who + " » accepted, but couldn't get through.",
                        NamedTextColor.YELLOW));
            }
        });
    }

    /** True when the source is a player whose client locale is Chinese; the console and unknown locales read English. */
    static boolean zh(CommandSource source) {
        if (!(source instanceof Player)) {
            return false;
        }
        Locale locale = ((Player) source).getPlayerSettings().getLocale();
        return locale != null && "zh".equalsIgnoreCase(locale.getLanguage());
    }

    /** The line in the player's language, or in Chinese and English while the client has not reported its settings. */
    static Component localized(Player player, Function<Boolean, Component> line) {
        if (player.hasSentPlayerSettings()) {
            return line.apply(zh(player));
        }
        return Component.text().append(line.apply(true)).append(Component.newline()).append(line.apply(false)).build();
    }

    private Component routingDisabled(boolean zh) {
        String text;
        if (!onlineMode) {
            text = zh ? "此代理处于离线模式，Felis 功能已禁用。"
                      : "Felis is disabled on this proxy because it runs in offline mode.";
        } else if (config.signInOnly()) {
            text = zh ? "Felis 在此代理上只负责登录，服务器与路由由代理自行管理。"
                      : "Felis only handles sign-in on this proxy; the proxy keeps its own servers and routing.";
        } else {
            text = zh ? "此代理上的 Felis 路由未能启动，请联系管理员查看代理日志。"
                      : "Felis routing did not start on this proxy. Ask an administrator to check the proxy log.";
        }
        return Component.text(text, NamedTextColor.YELLOW);
    }

    private boolean isUserServer(String name) {
        return !isSystemServer(name) && registry.isManaged(name);
    }

    private boolean isSystemServer(String name) {
        return config.loginServer().equalsIgnoreCase(name)
                || config.lobbyServer().equalsIgnoreCase(name);
    }

    private static String claimError(LinkException e, String server, boolean zh) {
        if ("feature_disabled".equals(e.errorCode())) {
            return zh ? "此平台由管理员分配服务器，不开放认领。"
                      : "Servers on this platform are assigned by its administrators and can't be claimed.";
        }
        if ("server_protected".equals(e.errorCode())) {
            return zh ? "「" + server + "」受保护，不开放认领。"
                      : "« " + server + " » is protected and can't be claimed.";
        }
        if ("server_retiring".equals(e.errorCode())) {
            return zh ? "「" + server + "」正在释放、删除或归档，暂时无法认领。"
                      : "« " + server + " » is being released, deleted or archived and can't be claimed now.";
        }
        if ("quota_exceeded".equals(e.errorCode())) {
            return zh ? "「" + server + "」超出了你的配额（服务器数量、CPU、内存或存储），无法认领。请联系平台所有者提高配额。"
                      : "« " + server + " » does not fit in your quota (servers, CPU, memory or storage), so you can't claim it. "
                        + "Ask the platform owner to raise it.";
        }
        if ("claim_cpu_limit_required".equals(e.errorCode())) {
            return zh ? "你的账户设有 CPU 配额，而「" + server + "」没有 CPU 上限，无法认领。请联系管理员为它设置 CPU 上限。"
                      : "Your account has a CPU quota and « " + server + " » has no CPU limit, so you can't claim it. "
                        + "Ask an administrator to set its CPU limit.";
        }
        if ("link_unconfirmed".equals(e.errorCode())) {
            return zh ? "此游戏账号由 Felis 面板直接关联，尚未在游戏内确认。请先运行 /link，并在 Felis 面板中输入绑定码，然后再认领服务器。"
                      : "This game account was linked from the Felis panel without an in-game code. "
                        + "Run /link and enter the code in the Felis panel, then claim the server.";
        }
        switch (e.statusCode()) {
            case 412:
                return zh ? "请先在 Felis 面板中绑定账户，再认领服务器。"
                          : "Link your account in the Felis panel before claiming a server.";
            case 403:
                return zh ? "你无权认领「" + server + "」。"
                          : "You're not allowed to claim « " + server + " ».";
            case 409:
                return zh ? "「" + server + "」已有主人。"
                          : "« " + server + " » is already owned.";
            case 404:
                return zh ? "「" + server + "」已不可用。"
                          : "« " + server + " » is no longer available.";
            case 0:
                return zh ? "Felis 暂时不可用——请稍后再试。"
                          : "Felis is temporarily unavailable — please try again.";
            default:
                return zh ? "现在无法认领「" + server + "」。请稍后再试。"
                          : "Couldn't claim « " + server + " » right now. Please try again.";
        }
    }

    private static String migrateError(LinkException e, boolean zh) {
        if ("link_unconfirmed".equals(e.errorCode())) {
            return zh ? "此游戏账号由 Felis 面板直接关联，尚未在游戏内确认。请先运行 /link，并在 Felis 面板中输入绑定码，然后再发起迁移。"
                      : "This game account was linked from the Felis panel without an in-game code. "
                        + "Run /link and enter the code in the Felis panel, then start the migration again.";
        }
        switch (e.statusCode()) {
            case 404:
                return zh ? "请先在 Felis 面板中绑定账户，再进行迁移。"
                          : "Link your account in the Felis panel before migrating.";
            case 409:
                return zh ? "此账户无法发起迁移：账户已迁移、已停用，或为平台所有者账户。"
                          : "This account can't start a migration: it was already migrated or retired, or it is the platform owner's.";
            case 0:
                return zh ? "Felis 暂时不可用——请稍后再试。"
                          : "Felis is temporarily unavailable — please try again.";
            default:
                return zh ? "现在无法发起迁移。请稍后再试。"
                          : "Couldn't start the migration right now. Please try again.";
        }
    }

    private static String opApproveError(LinkException e, String code, boolean zh) {
        switch (e.statusCode()) {
            case 403:
                if ("link_unconfirmed".equals(e.errorCode())) {
                    return zh ? "此游戏账号由 Felis 面板直接关联，尚未在游戏内确认。请先运行 /link，并在 Felis 面板中输入绑定码，然后再批准登录。"
                              : "This game account was linked from the Felis panel without an in-game code. "
                                + "Run /link and enter the code in the Felis panel, then approve the sign-in.";
                }
                return zh ? "只有已绑定的管理员才能批准管理员登录。"
                          : "Only a linked administrator may approve an operator sign-in.";
            case 404:
                return zh ? "没有携带该码的待处理管理员登录（可能已过期）。"
                          : "No pending operator sign-in with that code (it may have expired).";
            case 409:
                if ("op_login_already_approved".equals(e.errorCode())) {
                    return zh ? "该登录已获批准，对方可以完成登录。"
                              : "That sign-in is already approved. They can finish signing in.";
                }
                return zh ? "该登录属于另一个账户，未批准。运行 /felis web op approve " + code + " 查看是谁的登录。"
                          : "That sign-in is for a different account, so it was not approved. Run /felis web op approve "
                            + code + " to see whose it is.";
            case 0:
                return zh ? "Felis 暂时不可用——请稍后再试。"
                          : "Felis is temporarily unavailable — please try again.";
            default:
                return zh ? "现在无法批准该登录。请稍后再试。"
                          : "Couldn't approve that sign-in right now. Please try again.";
        }
    }

    private static void helpLine(CommandSource source, String cmd, String desc) {
        source.sendMessage(Component.text("  " + cmd + " ", NamedTextColor.WHITE)
                .append(Component.text("— " + desc, NamedTextColor.GRAY)));
    }

    private static Component field(String key, String value) {
        return field(key, Component.text(value, NamedTextColor.WHITE));
    }

    private static Component field(String key, Component value) {
        return Component.text("  " + key + ": ", NamedTextColor.GRAY).append(value);
    }
}
