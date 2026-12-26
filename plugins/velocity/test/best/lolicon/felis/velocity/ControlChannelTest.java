package best.lolicon.felis.velocity;

import best.lolicon.felis.link.Control;
import best.lolicon.felis.link.ControlFrame;
import best.lolicon.felis.link.FelisApiClient;
import best.lolicon.felis.link.LinkConfig;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.event.connection.DisconnectEvent;
import com.velocitypowered.api.event.connection.PluginMessageEvent;
import com.velocitypowered.api.proxy.ServerConnection;
import com.velocitypowered.api.proxy.messages.ChannelIdentifier;
import com.velocitypowered.api.proxy.messages.MinecraftChannelIdentifier;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import com.velocitypowered.api.proxy.server.ServerInfo;

import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;

public final class ControlChannelTest {

    private static final String SERVERS = "/api/v1/internal/servers/";

    private static int checks;
    private static int nextPlayer = 1;

    private static Fakes.Net net;
    private static Fakes.Log log;
    private static Fakes.Api api;
    private static WaitingRouter router;
    private static ControlChannel channel;
    private static RegisteredServer login;
    private static RegisteredServer lobby;
    private static RegisteredServer beta;

    public static void main(String[] args) throws Exception {
        net = new Fakes.Net();
        log = new Fakes.Log();
        api = new Fakes.Api();
        try {
            FelisApiClient client = new FelisApiClient(new LinkConfig(api.url(), "t", Duration.ofSeconds(10), Duration.ofSeconds(10)));
            ServerRegistry reg = new ServerRegistry(net.proxy, log.logger, new BackendProtocols(null), "mc.test");
            // Deliberately unsorted: the tile list must come back sorted.
            reg.refresh(List.of(
                    view("gamma", false, "10.43.0.5:25565"),
                    view("login", true, "10.43.0.1:25565"),
                    view("beta", true, "10.43.0.4:25565"),
                    view("lobby", true, "10.43.0.2:25565"),
                    view("alpha", false, "10.43.0.3:25565")));
            FelisVelocityPlugin plugin =
                    new FelisVelocityPlugin(net.proxy, log.logger, Files.createTempDirectory("felis-control"));
            router = new WaitingRouter(net.proxy, log.logger, client, reg, plugin, "login", "lobby");
            channel = new ControlChannel(net.proxy, log.logger, client, router, reg, plugin, "login", "lobby");
            login = net.proxy.getServer("login").orElseThrow();
            lobby = net.proxy.getServer("lobby").orElseThrow();
            beta = net.proxy.getServer("beta").orElseThrow();

            channel.register();
            assertEq("register opens felis:control", List.of("felis:control"), List.copyOf(net.channels));

            consumption();
            sources();
            lists();
            statusQueries(reg, plugin);
            claims();
            wakeAndTransfer();
            budget();
        } finally {
            api.close();
        }
        System.out.println("ControlChannelTest OK (" + checks + " checks)");
    }

    private static void consumption() {
        Fakes.FakePlayer p = player(true);
        PluginMessageEvent other = message(p.on(lobby), MinecraftChannelIdentifier.create("other", "x"),
                Control.encode(ControlFrame.statusQuery("alpha")));
        assertEq("another channel is left alone", true, other.getResult().isAllowed());

        PluginMessageEvent fromClient = new PluginMessageEvent(p.player, p.on(lobby), ControlChannel.CHANNEL,
                Control.encode(ControlFrame.statusQuery("alpha")));
        channel.onPluginMessage(fromClient);
        assertEq("a client's frame is consumed", false, fromClient.getResult().isAllowed());

        PluginMessageEvent junk = message(p.on(lobby), ControlChannel.CHANNEL,
                "not a frame".getBytes(StandardCharsets.UTF_8));
        assertEq("a malformed frame is consumed", false, junk.getResult().isAllowed());
        assertEq("... and neither is answered", 0, p.pluginMessages.size());
        assertEq("... nor reaches felis-api", 0, api.count("GET " + SERVERS + "alpha/menu"));
    }

    private static void sources() {
        // A user backend is running its owner's plugins: refused, logged once a minute.
        Fakes.FakePlayer p = player(true);
        PluginMessageEvent e = message(p.on(beta), ControlChannel.CHANNEL,
                Control.encode(ControlFrame.wakeRequest(p.name, "alpha")));
        assertEq("user backend: consumed", false, e.getResult().isAllowed());
        message(p.on(beta), ControlChannel.CHANNEL, Control.encode(ControlFrame.wakeRequest(p.name, "alpha")));
        assertEq("user backend: logged once", 1, log.count("WARN", "refused felis:control frame from backend beta"));
        assertEq("user backend: not woken", 0, api.count("POST " + SERVERS + "alpha/wake"));
        // A user backend is refused on its source alone, so even a nesting bomb is logged as a refusal.
        RegisteredServer delta = Fakes.server(new ServerInfo("delta", InetSocketAddress.createUnresolved("10.43.0.6", 25565)));
        PluginMessageEvent bomb = message(p.on(delta), ControlChannel.CHANNEL,
                "[".repeat(30_000).getBytes(StandardCharsets.UTF_8));
        assertEq("user backend bomb: consumed", false, bomb.getResult().isAllowed());
        assertEq("user backend bomb: refused", 1, log.count("WARN", "refused felis:control frame from backend delta"));

        // The login gate's frames are small: an oversized one is dropped unread.
        Fakes.FakePlayer big = player(true);
        String padded = new String(Control.encode(ControlFrame.loginRelease(big.name)), StandardCharsets.UTF_8)
                .replace("{", "{" + " ".repeat(ControlChannel.MAX_FRAME_BYTES));
        message(big.on(login), ControlChannel.CHANNEL, padded.getBytes(StandardCharsets.UTF_8));
        assertEq("oversized LoginRelease: nothing moved", 0, big.connects.size());

        // LoginRelease belongs to the login gate alone.
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.loginRelease(p.name)));
        assertEq("lobby's LoginRelease: nothing moved", 0, p.connects.size());
        assertEq("lobby's LoginRelease: logged", 1, log.count("WARN", "refused felis:control 'LoginRelease' from backend lobby"));
        message(p.on(login), ControlChannel.CHANNEL, Control.encode(ControlFrame.loginRelease(p.name)));
        assertEq("login's LoginRelease: moved to the lobby", List.of("lobby"), List.copyOf(p.connects));

        // A StatusQuery for an unmanaged server gets an answer, so the tile stops loading, without echoing a malformed name.
        Fakes.FakePlayer q = player(true);
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("nope")));
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("lobby")));
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("../x")));
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.wakeRequest(q.name, "nope")));
        List<ControlFrame> r = frames(q);
        assertEq("bad server: three answers, none for the wake", 3, r.size());
        assertEq("unknown server", "Error not_found nope", brief(r.get(0)));
        assertEq("system server", "Error not_found lobby", brief(r.get(1)));
        assertEq("malformed name not echoed", "Error not_found null", brief(r.get(2)));
        assertEq("bad server: no felis-api call", 0, api.count("POST " + SERVERS + "nope/wake"));

        // The tile list: user servers only, sorted; no verdicts known for this player.
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        Fakes.await("list answered", () -> q.pluginMessages.size() == 4);
        List<ControlFrame> all = frames(q);
        ControlFrame list = all.get(all.size() - 1);
        assertEq("list type", ControlFrame.LIST_UPDATE, list.type());
        assertEq("list: user servers, sorted", List.of("alpha", "beta", "gamma"), list.servers());
        assertEq("list: no verdicts", List.of(), list.access());
    }

    private static void lists() throws Exception {
        String accessPath = "GET /api/v1/internal/player/menu-access/";

        // The player's own servers lead, and a verdict for a server the proxy does not route makes no tile.
        Fakes.FakePlayer p = player(true);
        api.access.put(p.id, Map.of("gamma", "owner", "alpha", "owner_only", "beta", "wake", "zeta", "wake"));
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        Fakes.await("list with verdicts", () -> p.pluginMessages.size() == 1);
        ControlFrame f = frames(p).get(0);
        assertEq("own servers first, then by name", List.of("gamma", "alpha", "beta"), f.servers());
        assertEq("verdicts aligned with the names", List.of("owner", "owner_only", "wake"), f.access());
        assertEq("asked felis-api about the connection's player", 1, api.count(accessPath + p.id));

        // felis-api down: the names still go out, sorted, without verdicts.
        api.menuAccessError = "500 internal";
        Fakes.FakePlayer d = player(true);
        api.access.put(d.id, Map.of("gamma", "owner"));
        message(d.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        Fakes.await("list while felis-api is down", () -> d.pluginMessages.size() == 1);
        ControlFrame down = frames(d).get(0);
        assertEq("felis-api down: names, sorted", List.of("alpha", "beta", "gamma"), down.servers());
        assertEq("felis-api down: no verdicts", List.of(), down.access());
        api.menuAccessError = null;

        // Past a full call pool (8 in flight, 64 waiting) the rest are answered at once with the names alone.
        CountDownLatch hold = new CountDownLatch(1);
        api.menuAccessHold = hold;
        Fakes.FakePlayer b = player(true);
        api.access.put(b.id, Map.of("gamma", "owner"));
        try {
            for (int i = 0; i < 80; i++) {
                message(b.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
            }
            List<ControlFrame> inline = frames(b);
            assertEq("pool full: the overflow answered at once (" + inline.size() + ")",
                    true, inline.size() >= 8 && inline.size() <= 16);
            for (ControlFrame x : inline) {
                assertEq("pool full: names only", "[alpha, beta, gamma] []", x.servers() + " " + x.access());
            }
        } finally {
            hold.countDown();
            api.menuAccessHold = null;
        }
        Fakes.await("held lists answered", () -> b.pluginMessages.size() == 80);
        List<ControlFrame> after = frames(b);
        assertEq("held lists carry verdicts", "[gamma, alpha, beta] [owner, , ]",
                after.get(after.size() - 1).servers() + " " + after.get(after.size() - 1).access());

        // The cap cuts after the ordering: a player's own servers are never the ones dropped.
        List<String> many = new ArrayList<>();
        for (int i = 0; i < ControlChannel.MAX_LISTED + 100; i++) {
            many.add(String.format("s%03d", i));
        }
        ControlFrame capped = ControlChannel.menuList(many, Map.of("s599", "owner", "s001", "wake"));
        assertEq("cap: size", ControlChannel.MAX_LISTED, capped.servers().size());
        assertEq("cap: own server kept, first", "s599 owner", capped.servers().get(0) + " " + capped.access().get(0));
        assertEq("cap: then by name", "s000 s001 wake", capped.servers().get(1) + " "
                + capped.servers().get(2) + " " + capped.access().get(2));
        assertEq("cap: the tail is what goes", "s498", capped.servers().get(ControlChannel.MAX_LISTED - 1));

        // The worst case (longest names, longest verdict on every tile) still fits one plugin message.
        List<String> longest = new ArrayList<>();
        Map<String, String> worst = new java.util.HashMap<>();
        for (int i = 0; i < ControlChannel.MAX_LISTED + 100; i++) {
            String n = String.format("%032d", i);
            longest.add(n);
            worst.put(n, "link_unconfirmed");
        }
        int bytes = Control.encode(ControlChannel.menuList(longest, worst)).length;
        assertEq("worst case fits one plugin message (" + bytes + " bytes)", true, bytes < 32767);
    }

    private static void statusQueries(ServerRegistry reg, FelisVelocityPlugin plugin) throws Exception {
        api.claimable.add("alpha");
        Fakes.FakePlayer p = player(true);
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("alpha")));
        Fakes.await("status answered", () -> p.pluginMessages.size() == 1);
        ControlFrame s = frames(p).get(0);
        assertEq("status type", ControlFrame.STATUS_UPDATE, s.type());
        assertEq("status fields", "alpha Stopped false 3/20 claimable=true",
                s.server() + " " + s.phase() + " " + s.ready() + " " + s.playersOnline() + "/" + s.playersMax()
                        + " claimable=" + s.claimable());

        // A second player within the TTL is answered from the shared projection, at once.
        Fakes.FakePlayer q = player(true);
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("alpha")));
        assertEq("shared answer is immediate", 1, q.pluginMessages.size());
        assertEq("shared answer is the same", "alpha Stopped false", brief3(frames(q).get(0)));
        assertEq("felis-api read once", 1, api.count("GET " + SERVERS + "alpha/menu"));

        // felis-api's own refusal comes back as its code and message.
        api.menuError.put("gamma", "404 not_found");
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("gamma")));
        Fakes.await("refusal answered", () -> p.pluginMessages.size() == 2);
        ControlFrame refused = frames(p).get(1);
        assertEq("refusal", "Error not_found gamma", brief(refused));
        assertEq("refusal message", "stub not_found", refused.message());

        // A transport failure never shows its internals (host, port) to the player.
        int closed;
        try (ServerSocket probe = new ServerSocket(0, 1, InetAddress.getLoopbackAddress())) {
            closed = probe.getLocalPort();
        }
        FelisApiClient dead = new FelisApiClient(new LinkConfig("http://127.0.0.1:" + closed, "t",
                Duration.ofSeconds(10), Duration.ofSeconds(10)));
        ControlChannel cut = new ControlChannel(net.proxy, log.logger, dead, router, reg, plugin, "login", "lobby");
        Fakes.FakePlayer t = player(true);
        cut.onPluginMessage(new PluginMessageEvent(t.on(lobby), t.player, ControlChannel.CHANNEL,
                Control.encode(ControlFrame.statusQuery("beta"))));
        Fakes.await("transport failure answered", () -> t.pluginMessages.size() == 1);
        ControlFrame down = frames(t).get(0);
        assertEq("transport failure code", "Error transport_error beta", brief(down));
        assertEq("transport failure message",
                "Felis 暂时不可用，请稍后再试 / Felis is temporarily unavailable — please try again.", down.message());
    }

    private static void claims() {
        // On a platform that requires a sign-in, a claim by a player who has not signed in never wakes.
        api.claimError.put("gamma", "412 not_linked");
        Fakes.FakePlayer u = player(false);
        u.current = lobby;
        message(u.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.claimRequest("someone-else", "gamma")));
        Fakes.await("claim refusal answered", () -> u.pluginMessages.size() == 1);
        assertEq("claim refused", "Error not_linked gamma", brief(frames(u).get(0)));
        Fakes.await("told to sign in", () -> u.said("Finish signing in before joining a server"));
        assertEq("claim refused: not woken", 0, api.count("POST " + SERVERS + "gamma/wake"));
        assertEq("the claim acted as the connection's player",
                true, api.bodies.get("POST " + SERVERS + "gamma/claim").contains(u.id.toString()));

        // A player whom the sign-in rule admits still joins the server that cannot be claimed.
        Fakes.FakePlayer g = player(true);
        g.current = lobby;
        message(g.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.claimRequest(g.name, "gamma")));
        Fakes.await("unclaimable server woken", () -> api.count("POST " + SERVERS + "gamma/wake") == 1);
        Fakes.await("joiner queued", () -> router.waitingCount() == 1);

        Fakes.FakePlayer p = player(true);
        p.current = lobby;
        // The shared answer is warmed right before, so only the claim can have dropped it.
        Fakes.FakePlayer w = player(true);
        int reads = api.count("GET " + SERVERS + "alpha/menu");
        message(w.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("alpha")));
        Fakes.await("warm status", () -> w.pluginMessages.size() == 1);
        int warm = api.count("GET " + SERVERS + "alpha/menu");
        assertEq("warmed (read at most once more)", true, warm == reads || warm == reads + 1);
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.claimRequest(p.name, "alpha")));
        Fakes.await("claimed server woken", () -> api.count("POST " + SERVERS + "alpha/wake") == 1);
        Fakes.await("claimer queued", () -> router.waitingCount() == 2);
        assertEq("the wake acted as the connection's player",
                true, api.bodies.get("POST " + SERVERS + "alpha/wake").contains(p.id.toString()));
        Fakes.FakePlayer q = player(true);
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.statusQuery("alpha")));
        Fakes.await("fresh status after the claim", () -> q.pluginMessages.size() == 1);
        assertEq("status re-read after the claim", warm + 1, api.count("GET " + SERVERS + "alpha/menu"));
    }

    private static void wakeAndTransfer() {
        // The lobby hears TransferReady just before the proxy moves the player.
        Fakes.FakePlayer p = player(true);
        p.current = lobby;
        message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.wakeRequest("forged-name", "gamma")));
        Fakes.await("gamma woken", () -> api.count("POST " + SERVERS + "gamma/wake") == 2);
        Fakes.await("waker queued", () -> router.waitingCount() == 3);
        api.ready.put("gamma", true);
        router.tick();
        List<ControlFrame> r = frames(p);
        assertEq("one frame to the lobby", 1, r.size());
        assertEq("transfer ready", ControlFrame.TRANSFER_READY + " " + p.name + " gamma",
                r.get(0).type() + " " + r.get(0).player() + " " + r.get(0).server());
        assertEq("then moved", List.of("gamma"), List.copyOf(p.connects));

        // For a running one it is a join: TransferReady and the move at once, no wake.
        Fakes.FakePlayer j = player(true);
        j.current = lobby;
        message(j.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.wakeRequest(j.name, "beta")));
        Fakes.await("running server joined", () -> j.connects.size() == 1);
        List<ControlFrame> jr = frames(j);
        assertEq("running server: one frame to the lobby", 1, jr.size());
        assertEq("running server: transfer ready", ControlFrame.TRANSFER_READY + " " + j.name + " beta",
                jr.get(0).type() + " " + jr.get(0).player() + " " + jr.get(0).server());
        assertEq("running server: moved", List.of("beta"), List.copyOf(j.connects));
        assertEq("running server: never woken", 0, api.count("POST " + SERVERS + "beta/wake"));
    }

    private static void budget() {
        // Count one answer per accepted frame, including immediate busy replies, while excess frames are throttled.
        Fakes.FakePlayer p = player(true);
        for (int i = 0; i < 150; i++) {
            message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        }
        int answered = settled(p, 96);
        assertEq("flood cut at the burst (plus what refilled meanwhile): " + answered,
                true, answered >= 96 && answered <= 99);

        // Another player has a budget of their own.
        Fakes.FakePlayer q = player(true);
        message(q.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        assertEq("other player unaffected", 1, settled(q, 1));

        // Leaving the proxy forgets the budget: a fresh burst, far more than a refill.
        channel.onDisconnect(new DisconnectEvent(p.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));
        p.pluginMessages.clear();
        for (int i = 0; i < 50; i++) {
            message(p.on(lobby), ControlChannel.CHANNEL, Control.encode(ControlFrame.listRequest()));
        }
        assertEq("budget forgotten on disconnect", 50, settled(p, 50));
    }

    // settled waits for at least min answers and then for 300 ms of silence, and returns how many there are.
    private static int settled(Fakes.FakePlayer p, int min) {
        Fakes.await(min + " answers", () -> p.pluginMessages.size() >= min);
        int seen = p.pluginMessages.size();
        long quietSince = System.nanoTime();
        while (System.nanoTime() - quietSince < 300_000_000L) {
            try {
                Thread.sleep(20);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new AssertionError("interrupted settling");
            }
            int now = p.pluginMessages.size();
            if (now != seen) {
                seen = now;
                quietSince = System.nanoTime();
            }
        }
        return seen;
    }

    private static Fakes.FakePlayer player(boolean linked) {
        int n = nextPlayer++;
        Fakes.FakePlayer p = new Fakes.FakePlayer(net, "player" + n, n);
        if (linked) {
            api.linked.add(p.id);
        }
        return p;
    }

    // message delivers a frame a backend sent up its connection toward its player.
    private static PluginMessageEvent message(ServerConnection source, ChannelIdentifier id, byte[] data) {
        PluginMessageEvent e = new PluginMessageEvent(source, source.getPlayer(), id, data);
        channel.onPluginMessage(e);
        return e;
    }

    private static List<ControlFrame> frames(Fakes.FakePlayer p) {
        List<ControlFrame> out = new ArrayList<>();
        synchronized (p.pluginMessages) {
            for (byte[] b : p.pluginMessages) {
                out.add(Control.decode(b));
            }
        }
        return out;
    }

    private static String brief(ControlFrame f) {
        return f.type() + " " + f.code() + " " + f.server();
    }

    private static String brief3(ControlFrame f) {
        return f.server() + " " + f.phase() + " " + f.ready();
    }

    // Use direct addresses only for running servers; stopped views carry the fallback server name.
    private static ServerView view(String name, boolean ready, String addr) {
        api.ready.put(name, ready);
        api.address.put(name, addr);
        return ServerView.fromJson(Map.of("name", name, "subdomain", name, "ready", ready,
                "phase", ready ? "Running" : "Stopped", "autostartPolicy", "public", "desiredState", "Running",
                "endpointMode", ready ? "direct" : "fallback", "endpointAddress", ready ? addr : "login",
                "playersMax", 20));
    }

    private static void assertEq(String what, Object want, Object got) {
        if (want == null ? got != null : !want.equals(got)) {
            throw new AssertionError(what + ": got " + got + ", want " + want);
        }
        checks++;
    }
}
