package best.lolicon.felis.velocity;

import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.proxy.ProxyPingEvent;
import com.velocitypowered.api.proxy.server.ServerPing;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.format.NamedTextColor;

import java.net.InetSocketAddress;
import java.util.Optional;
import java.util.function.Supplier;

// Answer pings from cached lifecycle data without contacting or waking sleeping backends.
public final class MotdResponder {
    private static final String PHASE_FAILED = "Failed";
    private static final String DESIRED_HIBERNATED = "Hibernated";

    // The longest ID; longer display names are cut so the state stays within the client's two lines.
    private static final int TITLE_MAX = 32;

    private final ServerRegistry registry;
    private final Supplier<EntryPolicy> entryPolicy;
    private final String loginServer;
    private final String lobbyServer;

    MotdResponder(ServerRegistry registry, Supplier<EntryPolicy> entryPolicy, String loginServer, String lobbyServer) {
        this.registry = registry;
        this.entryPolicy = entryPolicy;
        this.loginServer = loginServer;
        this.lobbyServer = lobbyServer;
    }

    @Subscribe
    public void onProxyPing(ProxyPingEvent event) {
        EntryPolicy policy = entryPolicy.get();
        String host = event.getConnection().getVirtualHost().map(InetSocketAddress::getHostString).orElse(null);
        Optional<ServerView> target = registry.entryTarget(policy, host, loginServer, lobbyServer)
                .filter(v -> !v.name().equalsIgnoreCase(loginServer) && !v.name().equalsIgnoreCase(lobbyServer));
        if (target.isEmpty()) {
            return; // the lobby, the login space or nowhere → leave the proxy's own MOTD
        }
        ServerView v = target.get();

        ServerPing.Builder b = event.getPing().asBuilder();
        boolean joinWakes = policy.offlineAction() == EntryPolicy.OfflineAction.WAKE;
        b.description(Component.text("« " + cut(v.title()) + " » ", NamedTextColor.AQUA)
                .append(Component.text(statusLine(v, joinWakes), statusColor(v))));
        int online = v.ready() ? v.playersOnline() : 0;
        b.onlinePlayers(online);
        b.maximumPlayers(Math.max(v.playersMax(), online));
        event.setPing(b.build());
    }

    private static String cut(String title) {
        if (title.codePointCount(0, title.length()) <= TITLE_MAX) {
            return title;
        }
        return title.substring(0, title.offsetByCodePoints(0, TITLE_MAX - 1)) + "…";
    }

    // Pings have no locale; prioritize start failures over desiredState Running when composing MOTD.
    static String statusLine(ServerView v, boolean joinWakes) {
        if (v.ready()) {
            return "在线 / online";
        }
        if (v.startGaveUp()) {
            return "启动失败，等服主处理 / failed to start — the owner has to restart it";
        }
        if (PHASE_FAILED.equals(v.phase())) {
            return "启动超时，稍后自动重试 / start timed out — retrying shortly";
        }
        if (v.retiring()) {
            return "正在放弃或删除，无法启动 / being given up or deleted — cannot be started";
        }
        if (v.crashStopped()) {
            return "多次崩溃后已停止，等服主处理 / stopped after repeated crashes — the owner has to start it";
        }
        if ("Running".equals(v.desiredState())) {
            return "启动中… / starting…";
        }
        // The ping carries no identity, so the line names who may wake the server by the join's own rule.
        boolean frozen = DESIRED_HIBERNATED.equals(v.desiredState());
        String zh = frozen ? "已休眠" : "已停止";
        String en = frozen ? "hibernated" : "stopped";
        if (!joinWakes) {
            return zh + " / " + en;
        }
        String zhWake = frozen ? "唤醒" : "启动";
        String enWake = frozen ? "resume" : "start";
        if ("public".equals(v.autostartPolicy())) {
            return zh + "，加入即" + zhWake + " / " + en + " — join to " + enWake;
        }
        if ("allowlist".equals(v.autostartPolicy())) {
            return zh + "，唤醒名单内玩家加入即" + zhWake + " / " + en + " — players on its wake list can " + enWake + " it";
        }
        return zh + "，仅服主与协作者可" + zhWake + " / " + en + " — only the owner and collaborators can " + enWake + " it";
    }

    static NamedTextColor statusColor(ServerView v) {
        if (v.ready()) {
            return NamedTextColor.GREEN;
        }
        if (v.startGaveUp()) {
            return NamedTextColor.RED;
        }
        if ("Running".equals(v.desiredState())) {
            return NamedTextColor.YELLOW;
        }
        return NamedTextColor.GRAY;
    }
}
