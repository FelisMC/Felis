package best.lolicon.felis.velocity;

import best.lolicon.felis.link.EntryPolicy;
import best.lolicon.felis.link.EntryPolicy.Mode;
import best.lolicon.felis.link.EntryPolicy.OfflineAction;
import best.lolicon.felis.link.EntryPolicy.WaitingSpace;
import best.lolicon.felis.link.FelisApiClient;
import best.lolicon.felis.link.LinkConfig;
import best.lolicon.felis.link.MonotonicClock;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.event.Continuation;
import com.velocitypowered.api.event.EventTask;
import com.velocitypowered.api.event.connection.DisconnectEvent;
import com.velocitypowered.api.event.player.KickedFromServerEvent;
import com.velocitypowered.api.event.player.PlayerChooseInitialServerEvent;
import com.velocitypowered.api.event.player.ServerConnectedEvent;
import com.velocitypowered.api.event.player.ServerPreConnectEvent;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import net.kyori.adventure.text.Component;

import java.nio.file.Files;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;

// Live client timing and the wall-clock queue timeout require integration testing.
public final class WaitingRouterTest {

    private static final String LINK = "GET /api/v1/internal/account/link/status/";
    private static final String SERVERS = "/api/v1/internal/servers/";

    private static int checks;
    private static int nextPlayer = 1;

    private static Fakes.Net net;
    private static Fakes.Log log;
    private static Fakes.Api api;
    private static ServerRegistry reg;
    private static FelisVelocityPlugin plugin;
    private static WaitingRouter router;
    private static RegisteredServer login;
    private static RegisteredServer lobby;
    private static RegisteredServer beta;

    public static void main(String[] args) throws Exception {
        net = new Fakes.Net();
        log = new Fakes.Log();
        api = new Fakes.Api();
        try {
            FelisApiClient client = new FelisApiClient(new LinkConfig(api.url(), "t", Duration.ofSeconds(10), Duration.ofSeconds(10)));
            reg = new ServerRegistry(net.proxy, log.logger, new BackendProtocols(null), "mc.test");
            reg.refresh(servers(true));
            plugin = new FelisVelocityPlugin(net.proxy, log.logger, Files.createTempDirectory("felis-routing"));
            router = new WaitingRouter(net.proxy, log.logger, client, reg, plugin, "login", "lobby");
            login = net.proxy.getServer("login").orElseThrow();
            lobby = net.proxy.getServer("lobby").orElseThrow();
            beta = net.proxy.getServer("beta").orElseThrow();
            // A stopped server's address field names its fallback, and "login" resolves nowhere when dialled.
            assertEq("a stopped server is not registered at its fallback's name", null, net.address("alpha"));

            hostRouting();
            loginGate();
            directEntry();
            wakeRefusals();
            queue();
            wakeAnswers();
            longStart();
            lostConnections();
            menuAndCommands();
            joins();
            slowApi();
            backToLobby();
            noLobby(client);
            disconnectAndRelease();
            automaticEntry();
        } finally {
            api.close();
        }
        System.out.println("WaitingRouterTest OK (" + checks + " checks)");
    }

    private static void automaticEntry() {
        reg.refresh(servers(true));
        api.ready.put("beta", true);
        router.setEntryPolicy(automatic(Mode.DIRECT, "beta", OfflineAction.DISCONNECT, ""));
        Fakes.FakePlayer direct = player("alpha.mc.test", false);
        assertEq("automatic direct ignores hostname and web linking", "beta", choose(direct));
        assertEq("automatic does not query link status", 0, api.count(LINK + direct.id));
        Fakes.FakePlayer barred = player(null, false);
        api.barred.add(barred.id);
        assertEq("barred automatic connection has no destination", null, choose(barred));
        assertEq("barred automatic connection explained", true, barred.disconnectedWith != null && barred.disconnectedWith.contains("barred"));
        api.linkDown = true;
        assertEq("identity service failure fails closed", null, choose(player(null, false)));
        api.linkDown = false;
        router.setEntryPolicy(automatic(Mode.DIRECT, "alpha", OfflineAction.FALLBACK, "beta"));
        api.ready.put("alpha", false);
        assertEq("offline destination uses configured fallback", "beta", choose(player(null, false)));
        router.setEntryPolicy(automatic(Mode.DIRECT, "alpha", OfflineAction.DISCONNECT, ""));
        assertEq("offline disconnect has no destination", null, choose(player(null, false)));
        router.setEntryPolicy(automatic(Mode.DOMAIN, "beta", OfflineAction.DISCONNECT, ""));
        assertEq("unknown hostname uses default", "beta", choose(player("unknown.mc.test", false)));
        router.setEntryPolicy(automatic(Mode.DIRECT, "alpha", OfflineAction.WAKE, ""));
        api.ready.put("login", true);
        Fakes.FakePlayer waiting = player(null, false);
        int before = api.count("POST " + SERVERS + "alpha/wake");
        assertEq("automatic startup waits in Limbo", "login", choose(waiting));
        assertEq("automatic startup requests wake", before + 1, api.count("POST " + SERVERS + "alpha/wake"));
        waiting.current = login;
        router.onServerConnected(new ServerConnectedEvent(waiting.player, login, null));
        assertEq("Limbo waiting immediately shows destination progress", true, waiting.said("Waiting for « alpha »"));
        api.ready.put("alpha", true);
        router.tick();
        assertEq("automatic wait transfers without panel account", List.of("alpha"), List.copyOf(waiting.connects));
        api.ready.put("alpha", false);
        api.ready.put("login", false);
        int wakes = api.count("POST " + SERVERS + "alpha/wake");
        Fakes.FakePlayer noSpace = player(null, false);
        assertEq("stopped waiting space rejects connection", null, choose(noSpace));
        assertEq("stopped waiting space does not initiate startup", wakes, api.count("POST " + SERVERS + "alpha/wake"));
        api.ready.put("login", true);
        Fakes.FakePlayer failed = player(null, false);
        assertEq("failed startup starts with a wait", "login", choose(failed));
        failed.current = login;
        api.gaveUp.add("alpha");
        router.tick();
        assertEq("failed startup disconnects Limbo wait", true, failed.disconnectedWith != null);
        api.gaveUp.remove("alpha");
        Fakes.FakePlayer revoked = player(null, false);
        assertEq("barred wait initially enters Limbo", "login", choose(revoked));
        revoked.current = login;
        api.barred.add(revoked.id);
        api.ready.put("alpha", true);
        router.tick();
        assertEq("blacklist revocation disconnects the wait with its reason", true, revoked.disconnectedWith != null && revoked.disconnectedWith.contains("barred"));
        api.ready.put("alpha", false);
        api.policy.put("alpha", "ownerOnly");
        assertEq("automatic wake cannot bypass owner-only startup", null, choose(player(null, false)));
        api.policy.remove("alpha");
        api.ready.put("lobby", true);
        router.setEntryPolicy(automatic(Mode.LOBBY, "", OfflineAction.DISCONNECT, ""));
        assertEq("lobby mode ignores a server hostname", "lobby", choose(player("beta.mc.test", false)));
        net.proxy.unregisterServer(net.proxy.getServer("login").orElseThrow().getServerInfo());
        net.proxy.unregisterServer(net.proxy.getServer("lobby").orElseThrow().getServerInfo());
        router.setEntryPolicy(automatic(Mode.DIRECT, "beta", OfflineAction.DISCONNECT, ""));
        assertEq("direct entry works without login or lobby registrations", "beta", choose(player(null, false)));
        router.setEntryPolicy(EntryPolicy.legacy());
    }

    // automatic is a policy that admits players without an account link and lets them wait in the login space.
    private static EntryPolicy automatic(Mode mode, String target, OfflineAction action, String fallback) {
        return new EntryPolicy(true, mode, target, false, action, WaitingSpace.LOGIN, fallback);
    }

    // "gone" is dropped by a later refresh, and "fresh" has no backend address yet.
    private static List<ServerView> servers(boolean withGone) {
        List<ServerView> list = new ArrayList<>(List.of(
                view("login", true, "10.43.0.1:25565"),
                view("lobby", true, "10.43.0.2:25565"),
                view("alpha", false, "10.43.0.3:25565"),
                view("beta", true, "10.43.0.4:25565"),
                view("gamma", false, "10.43.0.5:25565"),
                view("delta", false, "10.43.0.6:25565"),
                view("epsilon", false, "10.43.0.7:25565"),
                view("zeta", false, "10.43.0.8:25565"),
                view("eta", false, "10.43.0.21:25565"),
                view("theta", false, "10.43.0.22:25565"),
                view("iota", false, "10.43.0.23:25565"),
                view("kappa", false, "10.43.0.24:25565"),
                view("lambda", false, "10.43.0.25:25565"),
                view("omicron", false, "10.43.0.26:25565"),
                view("sigma", false, "10.43.0.27:25565"),
                view("upsilon", false, "10.43.0.28:25565"),
                view("omega", false, "10.43.0.29:25565"),
                view("fresh", false, null)));
        if (withGone) {
            list.add(view("gone", false, "10.43.0.9:25565"));
        }
        return list;
    }

    private static void hostRouting() {
        // The linked release goes to the lobby while the sleeping server is woken and the player queued.
        Fakes.FakePlayer p1 = player("alpha.mc.test", true);
        assertEq("fresh connection goes to login", "login", choose(p1));
        ServerPreConnectEvent e = release(p1);
        assertEq("sleeping target: released to the lobby", "lobby", allowedTo(e));
        assertEq("sleeping target: woken once", 1, api.count("POST " + SERVERS + "alpha/wake"));
        assertEq("sleeping target: told", true, p1.said("Starting « alpha »"));
        assertEq("sleeping target: queued", 1, router.waitingCount());
        assertEq("the release checked the link", 1, api.count(LINK + p1.id));

        // Until the connect lands, a repeated release from the gate goes to the ready server again.
        Fakes.FakePlayer p2 = signedIn("BETA.mc.test");
        assertEq("ready target: released to it", "beta", allowedTo(release(p2)));
        assertEq("ready target: retried release still goes to it", "beta", allowedTo(release(p2)));
        assertEq("ready target: no wake", 0, api.count("POST " + SERVERS + "beta/wake"));
        router.onServerConnected(new ServerConnectedEvent(p2.player, beta, login));
        assertEq("after the connect the target is spent", "lobby", allowedTo(release(p2)));

        // login.<root> is the gate, never a destination: remembering it would loop.
        Fakes.FakePlayer p3 = signedIn("login.mc.test");
        assertEq("login host: released to the lobby", "lobby", allowedTo(release(p3)));
        assertEq("login host: nothing woken", 0, api.count("POST " + SERVERS + "login/wake"));

        // A lobby felis-api reports as not ready is never woken through the queue.
        List<ServerView> lobbyDown = servers(true);
        lobbyDown.set(1, view("lobby", false, "10.43.0.2:25565"));
        reg.refresh(lobbyDown);
        Fakes.FakePlayer p4 = player("lobby.mc.test", true);
        choose(p4);
        assertEq("lobby host: released to the lobby", "lobby", allowedTo(release(p4)));
        assertEq("lobby host: not woken", 0, api.count("POST " + SERVERS + "lobby/wake"));
        assertEq("lobby host: not queued", 1, router.waitingCount());
        reg.refresh(servers(true));

        // Hosts that name no server fall through to the lobby.
        for (String host : new String[]{"nope.mc.test", "alpha.evil.test", "mc.test"}) {
            Fakes.FakePlayer p = signedIn(host);
            assertEq(host + ": released to the lobby", "lobby", allowedTo(release(p)));
        }
        assertEq("no stray wake from other hosts", 1, api.count("POST " + SERVERS + "alpha/wake"));

        // A reconnect never inherits the host of an earlier connection.
        Fakes.FakePlayer p5 = player("alpha.mc.test", true);
        choose(p5);
        p5.virtualHost = null;
        choose(p5);
        assertEq("reconnect: released to the lobby", "lobby", allowedTo(release(p5)));
        assertEq("reconnect: nothing woken", 1, api.count("POST " + SERVERS + "alpha/wake"));

        // A target that vanished between connect and release.
        Fakes.FakePlayer p6 = player("gone.mc.test", true);
        choose(p6);
        reg.refresh(servers(false));
        assertEq("vanished target: released to the lobby", "lobby", allowedTo(release(p6)));
        assertEq("vanished target: told", true, p6.said("« gone » is no longer available"));
        assertEq("vanished target: not woken", 0, api.count("POST " + SERVERS + "gone/wake"));
    }

    private static void loginGate() {
        Fakes.FakePlayer p = player(null, true);

        // Only a move out of login is gated.
        ServerPreConnectEvent first = new ServerPreConnectEvent(p.player, beta);
        assertEq("initial connect is not gated", null, router.onServerPreConnect(first));
        assertEq("... and keeps its target", "beta", allowedTo(first));
        ServerPreConnectEvent fromLobby = new ServerPreConnectEvent(p.player, beta, lobby);
        assertEq("a move from the lobby is not gated", null, router.onServerPreConnect(fromLobby));
        assertEq("... and keeps its target", "beta", allowedTo(fromLobby));

        // The gate may only release to the lobby, linked or not.
        Fakes.FakePlayer zh = player(null, true);
        zh.locale = Locale.SIMPLIFIED_CHINESE;
        ServerPreConnectEvent elsewhere = new ServerPreConnectEvent(zh.player, beta, login);
        assertEq("login to a user server: decided at once", null, router.onServerPreConnect(elsewhere));
        assertEq("login to a user server: denied", false, elsewhere.getResult().isAllowed());
        assertEq("login to a user server: told (zh)", true, zh.said("登录网关只能把玩家放行到大厅。"));
        assertEq("login to a user server: logged", 1, log.count("WARN", "denied login-gate transfer for " + zh.id));
        assertEq("login to a user server: no link lookup", 0, api.count(LINK + zh.id));

        // Unlinked: denied, and the gate's retries do not repeat the line.
        Fakes.FakePlayer unlinked = player(null, false);
        assertEq("unlinked: denied", false, release(unlinked).getResult().isAllowed());
        assertEq("unlinked: denied again", false, release(unlinked).getResult().isAllowed());
        assertEq("unlinked: told once", 1, count(unlinked.messages, "Finish signing in before leaving"));
        assertEq("unlinked: both asked felis-api", 2, api.count(LINK + unlinked.id));

        // felis-api down and no recent confirmation: fail closed.
        Fakes.FakePlayer unknown = player(null, true);
        api.linkDown = true;
        assertEq("api down, never confirmed: denied", false, release(unknown).getResult().isAllowed());
        assertEq("api down, never confirmed: told", true, unknown.said("temporarily unavailable"));
        assertEq("api down, never confirmed: logged", 1,
                log.count("WARN", "could not verify login release for " + unknown.id));
        api.linkDown = false;

        // felis-api down after a confirmation minutes ago: admitted, and said so.
        Fakes.FakePlayer known = player(null, true);
        assertEq("confirmed: released", "lobby", allowedTo(release(known)));
        api.linkDown = true;
        assertEq("api down, recently confirmed: released", "lobby", allowedTo(release(known)));
        assertEq("api down, recently confirmed: logged", 1, log.count("WARN", "admitting " + known.id));
        api.linkDown = false;
    }

    // Only a player felis-api confirms as linked and not barred may skip the login space.
    private static void directEntry() {
        assertEq("linked, server running: straight to it", "beta", choose(player("beta.mc.test", true)));
        assertEq("unlinked, server running: login space", "login", choose(player("beta.mc.test", false)));
        Fakes.FakePlayer barred = player("beta.mc.test", true);
        api.barred.add(barred.id);
        assertEq("barred, server running: login space", "login", choose(barred));
        api.linkDown = true;
        assertEq("link unknown, server running: login space", "login", choose(player("beta.mc.test", true)));
        api.linkDown = false;
        assertEq("linked, server stopped: login space", "login", choose(player("alpha.mc.test", true)));

        Fakes.FakePlayer back = player("lobby.mc.test", true);
        router.reconnect(back.player, "beta");
        assertEq("asked to reconnect: told", true, back.disconnectedWith.contains("Reconnect to enter it directly"));
        assertEq("back at the same address: straight to the server", "beta", choose(back));
        assertEq("the connection after that: the address decides", "lobby", choose(back));
        router.reconnect(back.player, "beta");
        back.virtualHost = "alpha.mc.test";
        assertEq("back at the address of another server: that address decides", "login", choose(back));
        router.reconnect(back.player, "beta");
        back.virtualHost = "203.0.113.5";
        assertEq("back at an address that names no server: straight to the server", "beta", choose(back));
        Fakes.FakePlayer stranger = player("lobby.mc.test", false);
        router.reconnect(stranger.player, "beta");
        assertEq("asked to reconnect, unlinked: login space", "login", choose(stranger));
    }

    private static void wakeRefusals() {
        // The first two come from the server's state, as on the real API.
        String[][] cases = {
                {"ownerOnly, not the owner", "« gamma » isn't running, and only its owner, collaborators and administrators can start it", null},
                {"retries spent", "« gamma » failed to start or stopped after crashing", null},
                {"409 maintenance_in_progress", "« gamma » is under maintenance", null},
                {"409 server_retiring", "« gamma » has been given up or is being deleted", null},
                {"409 world_reclaiming", "« gamma » sat idle too long and its world is being archived", null},
                {"409 conflict", "Couldn't start « gamma » right now", "wake gamma failed (status=409)"},
                {"503 at_capacity", "The limit on running servers has been reached, so « gamma » can't start right now", null},
                {"503 unavailable", "Couldn't start « gamma » right now", "wake gamma failed (status=503)"},
                {"500 internal", "Couldn't start « gamma » right now", "wake gamma failed (status=500)"},
        };
        for (String[] c : cases) {
            switch (c[0]) {
                case "ownerOnly, not the owner" -> api.policy.put("gamma", "ownerOnly");
                case "retries spent" -> {
                    api.phase.put("gamma", "Failed");
                    api.restarts.put("gamma", 3);
                    api.gaveUp.add("gamma");
                }
                default -> api.wakeError.put("gamma", c[0]);
            }
            int before = router.waitingCount();
            int warned = c[2] == null ? 0 : log.count("WARN", c[2]);
            Fakes.FakePlayer p = player("gamma.mc.test", true);
            choose(p);
            assertEq(c[0] + ": released to the lobby", "lobby", allowedTo(release(p)));
            assertEq(c[0] + ": told", true, p.said(c[1]));
            assertEq(c[0] + ": not queued", before, router.waitingCount());
            assertEq(c[0] + ": no promise of a start", false, p.said("Starting « gamma »"));
            if (c[2] != null) {
                assertEq(c[0] + ": logged", warned + 1, log.count("WARN", c[2]));
            } else {
                assertEq(c[0] + ": no generic failure on top", false, p.said("Couldn't start « gamma » right now"));
            }
            api.policy.remove("gamma");
            api.phase.remove("gamma");
            api.restarts.remove("gamma");
            api.gaveUp.remove("gamma");
            api.wakeError.remove("gamma");
        }
        // 429: the server is down and may not start yet, so the player waits and hears that nothing is starting.
        api.wakeError.put("gamma", "429 cooldown");
        int before = router.waitingCount();
        Fakes.FakePlayer p = player("gamma.mc.test", true);
        choose(p);
        release(p);
        assertEq("429: queued", before + 1, router.waitingCount());
        assertEq("429: told it starts after the cooldown", true, p.said("starts again once the start cooldown ends"));
        assertEq("429: no promise of a start", false, p.said("Starting « gamma »"));
        api.wakeError.remove("gamma");
    }

    private static void queue() {
        // Queue now: one player on alpha (hostRouting), one on gamma (the 429).
        Fakes.FakePlayer onAlpha = player("alpha.mc.test", true);
        choose(onAlpha);
        release(onAlpha);
        assertEq("queue holds three", 3, router.waitingCount());
        List<Fakes.FakePlayer> alphaWaiters = List.of(onAlpha);

        int alphaPolls = api.count("GET " + SERVERS + "alpha/status");
        int gammaPolls = api.count("GET " + SERVERS + "gamma/status");
        router.tick();
        assertEq("one status poll per server, however many wait on it", alphaPolls + 1,
                api.count("GET " + SERVERS + "alpha/status"));
        assertEq("gamma polled too", gammaPolls + 1, api.count("GET " + SERVERS + "gamma/status"));
        assertEq("nothing ready: nobody moved", 0, onAlpha.connects.size());
        assertEq("nothing ready: all still queued", 3, router.waitingCount());

        api.ready.put("alpha", true);
        router.tick();
        assertEq("alpha ready: registered from the poll, not the next refresh", "10.43.0.3:25565",
                net.address("alpha"));
        assertEq("alpha ready: its waiters moved", List.of("alpha"), List.copyOf(onAlpha.connects));
        assertEq("alpha ready: told", true, onAlpha.said("« alpha » is ready — moving you in"));
        assertEq("alpha ready: one poll again", alphaPolls + 2, api.count("GET " + SERVERS + "alpha/status"));
        assertEq("alpha ready: only gamma's waiter left", 1, router.waitingCount());
        for (Fakes.FakePlayer w : alphaWaiters) {
            assertEq("moved player checked linked again", true, api.count(LINK + w.id) >= 2);
        }

        // A waiter who left the proxy is dropped without polling for them.
        net.players.clear();
        int polls = api.count("GET " + SERVERS + "gamma/status");
        router.tick();
        assertEq("departed waiter dropped", 0, router.waitingCount());
        assertEq("departed waiter: no poll", polls, api.count("GET " + SERVERS + "gamma/status"));

        // Unlinked by the time the server is ready: dropped and told, not moved.
        Fakes.FakePlayer lapsed = player("delta.mc.test", true);
        choose(lapsed);
        release(lapsed);
        assertEq("lapsed: queued", 1, router.waitingCount());
        api.linked.remove(lapsed.id);
        api.ready.put("delta", true);
        router.tick();
        assertEq("lapsed: dropped", 0, router.waitingCount());
        assertEq("lapsed: not moved", 0, lapsed.connects.size());
        assertEq("lapsed: told", true, lapsed.said("no longer linked"));

        // alpha comes back behind a new address, and the waiter must go there.
        api.ready.put("alpha", false);
        reg.refresh(servers(false));
        assertEq("stopped: last direct registration kept", "10.43.0.3:25565", net.address("alpha"));
        Fakes.FakePlayer back = player("alpha.mc.test", true);
        choose(back);
        release(back);
        assertEq("stopped again: queued", 1, router.waitingCount());
        api.address.put("alpha", "10.43.0.13:25565");
        api.ready.put("alpha", true);
        router.tick();
        assertEq("new address: re-registered from the poll", "10.43.0.13:25565", net.address("alpha"));
        assertEq("new address: moved", List.of("alpha"), List.copyOf(back.connects));
        assertEq("new address: queue empty", 0, router.waitingCount());

        // Ready, but neither the registry nor the poll has an address for it yet.
        Fakes.FakePlayer early = player("fresh.mc.test", true);
        choose(early);
        release(early);
        api.ready.put("fresh", true);
        router.tick();
        assertEq("unregistered: still queued", 1, router.waitingCount());
        assertEq("unregistered: not moved", 0, early.connects.size());
        List<ServerView> list = servers(false);
        list.set(list.size() - 1, view("fresh", true, "10.43.0.10:25565"));
        reg.refresh(list);
        router.tick();
        assertEq("registered: moved", List.of("fresh"), List.copyOf(early.connects));
        assertEq("registered: queue empty", 0, router.waitingCount());
    }

    // The wakes that are not refused, each answered from the server's state as on the real API.
    private static void wakeAnswers() {
        assertEq("wake answers: queue empty to begin with", 0, router.waitingCount());

        // The wake must name the player who asked, because the gate reads nothing else.
        api.policy.put("lambda", "ownerOnly");
        Fakes.FakePlayer owner = player("lambda.mc.test", true);
        api.owner.put("lambda", owner.id);
        choose(owner);
        assertEq("owner: released to the lobby", "lobby", allowedTo(release(owner)));
        assertEq("owner: told it is starting", true, owner.said("Starting « lambda »"));
        assertEq("owner: queued", 1, router.waitingCount());
        assertEq("the wake carried the joining player", true,
                api.bodies.get("POST " + SERVERS + "lambda/wake").contains(owner.id.toString()));

        // Up since the player reached the login space, so the list still shows it as stopped.
        api.policy.put("omicron", "ownerOnly");
        Fakes.FakePlayer friend = signedIn("omicron.mc.test");
        api.ready.put("omicron", true);
        assertEq("up behind a stale list: released straight to it", "omicron", allowedTo(release(friend)));
        assertEq("up behind a stale list: not woken", 0, api.count("POST " + SERVERS + "omicron/wake"));
        assertEq("up behind a stale list: only the owner waits", 1, router.waitingCount());

        // Failed but inside its restart backoff, so the next attempt is coming and the wake is a 202.
        api.phase.put("sigma", "Failed");
        api.restarts.put("sigma", 1);
        Fakes.FakePlayer patient = player("sigma.mc.test", true);
        choose(patient);
        assertEq("in the backoff: released to the lobby", "lobby", allowedTo(release(patient)));
        assertEq("in the backoff: told it is starting", true, patient.said("Starting « sigma »"));
        assertEq("in the backoff: queued", 2, router.waitingCount());

        net.players.clear();
        router.tick();
        assertEq("wake answers: queue empty again", 0, router.waitingCount());
    }

    // Follow startup progress across retries rather than imposing a fixed cold-start timeout.
    private static void longStart() {
        assertEq("long start: queue empty to begin with", 0, router.waitingCount());
        AtomicLong now = new AtomicLong(1_000_000_000L);
        router.setClock(now::get);
        try {
            api.desired.put("eta", "Stopped");
            api.wakeError.put("eta", "429 world_busy");
            Fakes.FakePlayer early = player("eta.mc.test", true);
            choose(early);
            release(early);
            advance(now, 5 * 60, 2);
            assertEq("server being backed up: waiting", 1, router.waitingCount());
            assertEq("server being backed up: told why", true, early.said("« eta » is being backed up"));
            assertEq("server being backed up: no promise of a start", false, early.said("Starting « eta »"));
            api.wakeError.remove("eta");
            advance(now, 10, 2);
            assertEq("backup over: starts for the player", true, early.said("Starting « eta »"));
            net.players.clear();
            router.tick();

            // Starting, then Failed inside the backoff, a recreated pod, and up at 25 min.
            Fakes.FakePlayer slow = player("eta.mc.test", true);
            choose(slow);
            release(slow);
            api.phase.put("eta", "Starting");
            advance(now, 60, 30);
            assertEq("slow start: told how it is going", true, slow.said("« eta » is still starting (1 min so far)"));
            api.phase.put("eta", "Failed"); // the 300 s budget ran out; backoff until 6 min
            advance(now, 6 * 60, 30);
            assertEq("in the backoff: still waiting well past two minutes", 1, router.waitingCount());
            api.phase.put("eta", "Starting");
            api.restarts.put("eta", 1);
            advance(now, 30, 30);
            assertEq("recreated pod: told", true, slow.said("« eta » timed out starting; retrying automatically (attempt 1)"));
            advance(now, 18 * 60, 30);
            assertEq("25 minutes in: still waiting", 1, router.waitingCount());
            assertEq("25 minutes in: never given up on", false, slow.said("taking longer than expected"));
            int notices = count(slow.messages, "is still starting");
            assertEq("about one progress line a minute, not one a poll", true, notices >= 20 && notices <= 25);
            api.ready.put("eta", true);
            router.tick();
            assertEq("up at last: moved in", List.of("eta"), List.copyOf(slow.connects));
            assertEq("up at last: queue empty", 0, router.waitingCount());

            // The retries are spent: nothing is coming, and the player hears why.
            Fakes.FakePlayer spent = player("theta.mc.test", true);
            choose(spent);
            release(spent);
            api.phase.put("theta", "Failed");
            api.restarts.put("theta", 3);
            api.gaveUp.add("theta");
            advance(now, 2, 2);
            assertEq("given up: dropped", 0, router.waitingCount());
            assertEq("given up: told", true, spent.said("« theta » failed to start or stopped after crashing"));
            assertEq("given up: not moved", 0, spent.connects.size());

            // The API reads an informer cache, so one poll can still show the state from before the wake.
            Fakes.FakePlayer stopped = player("iota.mc.test", true);
            choose(stopped);
            release(stopped);
            api.desired.put("iota", "Stopped");
            advance(now, 2, 2);
            assertEq("one stopped poll: still waiting", 1, router.waitingCount());
            api.desired.put("iota", "Running");
            advance(now, 2, 2);
            api.desired.put("iota", "Stopped");
            advance(now, 2, 2);
            assertEq("a lag blip does not count toward the stop", 1, router.waitingCount());
            advance(now, 2, 2);
            assertEq("stopped: dropped", 0, router.waitingCount());
            assertEq("stopped: told", true, stopped.said("« iota » was stopped, so you're no longer waiting for it"));

            // felis-api stops answering: the waiter rides it out up to the one-hour limit.
            Fakes.FakePlayer blind = player("kappa.mc.test", true);
            choose(blind);
            release(blind);
            api.statusDown = true;
            advance(now, 59 * 60, 60);
            assertEq("api down: still waiting before the hour", 1, router.waitingCount());
            advance(now, 2 * 60, 60);
            assertEq("api down: dropped after the hour", 0, router.waitingCount());
            assertEq("api down: told", true, blind.said("« kappa » is taking longer than expected"));
            api.statusDown = false;

            // A status that never moves (an operator that is down) ends at the backstop.
            Fakes.FakePlayer stuck = player("kappa.mc.test", true);
            choose(stuck);
            release(stuck);
            api.phase.put("kappa", "Starting");
            advance(now, 59 * 60, 60);
            assertEq("stuck: still waiting before the hour", 1, router.waitingCount());
            advance(now, 2 * 60, 60);
            assertEq("stuck: dropped at the backstop", 0, router.waitingCount());
            assertEq("stuck: told", true, stuck.said("« kappa » is taking longer than expected"));
        } finally {
            router.setClock(MonotonicClock::millis);
        }
    }

    // felis-api still reports a server as ready in the first seconds after its process died.
    private static void lostConnections() {
        assertEq("lost connection: queue empty to begin with", 0, router.waitingCount());
        AtomicLong now = new AtomicLong(1_000_000_000L);
        router.setClock(now::get);
        try {
            Fakes.FakePlayer crashed = player(null, true);
            crashed.current = beta;
            Component lost = Component.translatable("velocity.error.internal-server-connection-error");
            assertEq("crash: sent to the lobby", "lobby", redirectedTo(kicked(crashed, beta, lost)));
            assertEq("crash: waits for the server", 1, router.waitingCount());
            advance(now, 60, 2);
            assertEq("crash: not dialled while the redirect is under way", 0, crashed.connects.size());
            crashed.current = lobby;
            advance(now, 2, 2);
            assertEq("crash: moved back in", List.of("beta"), List.copyOf(crashed.connects));

            Fakes.FakePlayer second = player(null, true);
            second.current = beta;
            kicked(second, beta, lost);
            second.current = lobby;
            advance(now, 8, 2);
            assertEq("crash: not dialled on the old state", 0, second.connects.size());
            advance(now, 2, 2);
            assertEq("crash: dialled ten seconds later", List.of("beta"), List.copyOf(second.connects));

            Fakes.FakePlayer banned = player(null, true);
            banned.current = beta;
            assertEq("kick: sent to the lobby", "lobby",
                    redirectedTo(kicked(banned, beta, Component.text("You are banned from this server"))));
            assertEq("kick: no way back", 0, router.waitingCount());

            // The login gate and the queue both bring a player back to a restarted lobby.
            Fakes.FakePlayer home = player(null, true);
            home.current = lobby;
            assertEq("lobby restart: sent to the login space", "login", redirectedTo(kicked(home, lobby, lost)));
            home.current = login;
            home.preConnect = target -> null; // the gate's own release is still being authorized
            advance(now, 10, 2);
            assertEq("lobby restart: the queue dialled too", true, home.said("« lobby » is ready — moving you in"));
            assertEq("lobby restart: queue empty", 0, router.waitingCount());
            assertEq("lobby restart: no failure reported", false, home.said("Couldn't connect you"));
        } finally {
            router.setClock(MonotonicClock::millis);
        }
    }

    private static String redirectedTo(KickedFromServerEvent.ServerKickResult result) {
        return result instanceof KickedFromServerEvent.RedirectPlayer to ? to.getServer().getServerInfo().getName() : null;
    }

    // advance moves the waiting queue's clock on by seconds, draining every step.
    private static void advance(AtomicLong now, int seconds, int step) {
        for (int s = 0; s < seconds; s += step) {
            now.addAndGet(step * 1000L);
            router.tick();
        }
    }

    private static void menuAndCommands() {
        List<String> notified = Collections.synchronizedList(new ArrayList<>());
        router.setMenuTransferListener((player, server) -> notified.add(player.getUsername() + "@" + server));

        Fakes.FakePlayer menu = player(null, true);
        menu.current = lobby;
        Fakes.FakePlayer command = player(null, true);
        command.current = lobby;
        router.enqueueFromMenu(menu.player, "epsilon");
        router.enqueueFromCommand(command.player, "epsilon");
        Fakes.await("both queued", () -> router.waitingCount() == 2);
        assertEq("each entry woke epsilon", 2, api.count("POST " + SERVERS + "epsilon/wake"));
        api.ready.put("epsilon", true);
        router.tick();
        assertEq("both moved (menu)", List.of("epsilon"), List.copyOf(menu.connects));
        assertEq("both moved (command)", List.of("epsilon"), List.copyOf(command.connects));
        assertEq("only the menu entry tells the lobby", List.of(menu.name + "@epsilon"), List.copyOf(notified));

        // A non-owner may join an already-running ownerOnly server without a policy-gated wake.
        api.policy.put("beta", "ownerOnly");
        Fakes.FakePlayer friend = player(null, true);
        friend.current = lobby;
        router.enqueueFromMenu(friend.player, "beta");
        Fakes.await("friend moved (menu)", () -> friend.connects.size() == 1);
        assertEq("running server via the menu: joined", List.of("beta"), List.copyOf(friend.connects));
        assertEq("running server via the menu: the lobby is told", true, notified.contains(friend.name + "@beta"));
        Fakes.FakePlayer friend2 = player(null, true);
        friend2.current = lobby;
        router.enqueueFromCommand(friend2.player, "beta");
        Fakes.await("friend moved (command)", () -> friend2.connects.size() == 1);
        assertEq("running server via /felis go: joined", List.of("beta"), List.copyOf(friend2.connects));
        assertEq("running server: never woken", 0, api.count("POST " + SERVERS + "beta/wake"));
        assertEq("running server: nobody refused", false, friend.said("can start it") || friend2.said("can start it"));
        api.policy.remove("beta");

        // Asking for the server the player is on is answered at once, case-insensitively.
        Fakes.FakePlayer there = player(null, true);
        there.current = beta;
        router.enqueueFromCommand(there.player, "BETA");
        assertEq("already there: told", true, there.said("You're already on « BETA »"));
        assertEq("already there: nothing asked", 0, api.count(LINK + there.id));

        // An invite to a stopped server goes through the policy-gated wake like any other entry.
        Fakes.FakePlayer invited = player(null, true);
        invited.current = lobby;
        router.enqueueFromCommand(invited.player, "beta");
        Fakes.await("invitee moved", () -> invited.connects.size() == 1);
        assertEq("invite to a running server: joined", List.of("beta"), List.copyOf(invited.connects));
        assertEq("invite to a running server: no wake", 0, api.count("POST " + SERVERS + "beta/wake"));

        Fakes.FakePlayer invitedStopped = player(null, true);
        invitedStopped.current = lobby;
        router.enqueueFromCommand(invitedStopped.player, "zeta");
        Fakes.await("zeta woken", () -> api.count("POST " + SERVERS + "zeta/wake") == 1);
        Fakes.await("invitee queued", () -> router.waitingCount() == 1);
        assertEq("invite to a stopped server: not moved yet", 0, invitedStopped.connects.size());

        Fakes.FakePlayer unlinked = player(null, false);
        unlinked.current = lobby;
        router.enqueueFromCommand(unlinked.player, "zeta");
        Fakes.await("unlinked told", () -> unlinked.said("Finish signing in before joining a server"));
        assertEq("unlinked command: no wake", 1, api.count("POST " + SERVERS + "zeta/wake"));
        assertEq("unlinked command: not queued", 1, router.waitingCount());
    }

    private static void joins() throws InterruptedException {
        Fakes.FakePlayer p = player(null, true);
        RegisteredServer alpha = net.proxy.getServer("alpha").orElseThrow();
        RegisteredServer stat = net.add("static", "10.0.0.50", 25565);
        router.onServerConnected(new ServerConnectedEvent(p.player, lobby, null));
        router.onServerConnected(new ServerConnectedEvent(p.player, login, null));
        router.onServerConnected(new ServerConnectedEvent(p.player, stat, lobby));
        router.onServerConnected(new ServerConnectedEvent(p.player, alpha, lobby));
        Fakes.await("alpha join reported", () -> api.count("POST " + SERVERS + "alpha/join-event") == 1);
        Thread.sleep(200); // let anything wrongly submitted for the others land too
        assertEq("lobby join not reported", 0, api.count("POST " + SERVERS + "lobby/join-event"));
        assertEq("login join not reported", 0, api.count("POST " + SERVERS + "login/join-event"));
        assertEq("unmanaged join not reported", 0, api.count("POST " + SERVERS + "static/join-event"));
        assertEq("no failure counted", 0L, plugin.stats().total(ProxyStats.Event.JOIN_EVENT_FAILED));

        api.joinStatus = 500;
        router.onServerConnected(new ServerConnectedEvent(p.player, beta, lobby));
        Fakes.await("failed join counted", () -> plugin.stats().total(ProxyStats.Event.JOIN_EVENT_FAILED) == 1);
        Fakes.await("failed join logged",
                () -> log.count("WARN", "join-event for " + p.id + " on beta failed (status=500)") == 1);
        api.joinStatus = 204;

        // A connect that fails without a reason from the backend puts the player back in the queue.
        long failed = plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED);
        int queued = router.waitingCount();
        Fakes.FakePlayer flaky = player(null, true);
        flaky.current = lobby;
        flaky.connectThrows = true;
        router.enqueueFromCommand(flaky.player, "beta");
        // The chat line is the last thing the failure path does; the requeue comes first.
        Fakes.await("unreachable: told it retries", () -> flaky.said("Couldn't reach « beta »; trying again shortly"));
        assertEq("unreachable: queued again", queued + 1, router.waitingCount());
        assertEq("unreachable: counted", failed + 1, plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED));
        assertEq("unreachable: logged", 1,
                log.count("WARN", "transfer of " + flaky.id + " to beta failed (attempt 1/3)"));
        assertEq("unreachable: no final word yet", false, flaky.said("Couldn't connect you"));
        flaky.connectThrows = false;
        int polls = api.count("GET " + SERVERS + "beta/status");
        router.tick();
        assertEq("retry: polled again", polls + 1, api.count("GET " + SERVERS + "beta/status"));
        assertEq("retry: dialled again, and in", List.of("beta", "beta"), List.copyOf(flaky.connects));
        assertEq("retry: out of the queue", queued, router.waitingCount());
        assertEq("retry: nothing more counted", failed + 1, plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED));

        // The third dropped dial is final, and a menu wait stays one through its retries, so the lobby hears each.
        List<String> told = Collections.synchronizedList(new ArrayList<>());
        router.setMenuTransferListener((pl, server) -> told.add(pl.getUsername() + "@" + server));
        Fakes.FakePlayer dropped = player(null, true);
        dropped.current = lobby;
        dropped.connectSucceeds = false;
        router.enqueueFromMenu(dropped.player, "beta");
        Fakes.await("dropped: queued again", () -> dropped.said("Couldn't reach « beta »; trying again shortly"));
        router.tick();
        assertEq("dropped: second dial", 2, dropped.connects.size());
        assertEq("dropped: queued after the second", queued + 1, router.waitingCount());
        router.tick();
        assertEq("dropped: third dial", 3, dropped.connects.size());
        assertEq("dropped: given up", queued, router.waitingCount());
        assertEq("dropped: told to try again", true, dropped.said("Couldn't connect you to « beta ». Please try again."));
        assertEq("dropped: one final word", 1, count(dropped.messages, "Couldn't connect you"));
        assertEq("dropped: every dial counted", failed + 4, plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED));
        String at = dropped.name + "@beta";
        assertEq("dropped: the lobby told before every dial", List.of(at, at, at), List.copyOf(told));
        router.tick();
        assertEq("dropped: no fourth dial", 3, dropped.connects.size());

        // A player already waiting for another server keeps that wait.
        Fakes.FakePlayer busy = player(null, true);
        busy.current = lobby;
        router.enqueueFromCommand(busy.player, "zeta");
        Fakes.await("busy: waiting for zeta", () -> router.waitingCount() == queued + 1);
        busy.connectThrows = true;
        router.enqueueFromCommand(busy.player, "beta");
        Fakes.await("busy: told", () -> busy.said("Couldn't connect you to « beta ». Please try again."));
        router.tick();
        assertEq("busy: beta not dialled again", 1, busy.connects.size());
        assertEq("busy: still waiting for zeta", queued + 1, router.waitingCount());
        router.onDisconnect(new DisconnectEvent(busy.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // A pre-connect listener that cancels the move is final too.
        Fakes.FakePlayer cancelled = player(null, true);
        cancelled.current = lobby;
        cancelled.preConnect = target -> null;
        router.enqueueFromCommand(cancelled.player, "beta");
        Fakes.await("cancelled: told", () -> cancelled.said("Couldn't connect you to « beta »"));
        assertEq("cancelled: not queued", queued, router.waitingCount());
        assertEq("failed transfers counted", failed + 6, plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED));

        // A backend that kicks the login says why, so its reason is shown and nothing dials again.
        Fakes.FakePlayer full = player(null, true);
        full.current = lobby;
        full.refusals.put("beta", "The server is full");
        router.enqueueFromCommand(full.player, "beta");
        Fakes.await("refused transfer: told the reason", () -> full.said("Couldn't connect you to « beta ». Reason: The server is full"));
        assertEq("refused transfer counted", failed + 7, plugin.stats().total(ProxyStats.Event.TRANSFER_FAILED));
        assertEq("refused transfer: no retry advice", false, full.said("try again"));
        assertEq("refused transfer: not queued", queued, router.waitingCount());
        router.tick();
        assertEq("refused transfer: dialled once", 1, full.connects.size());
    }

    // Serialize authorization per player across duplicate releases and clicks.
    private static void slowApi() throws InterruptedException {
        // The gate sends its release again while the first is still at the link check.
        Fakes.FakePlayer slow = player("upsilon.mc.test", true);
        assertEq("slow release: routed to login", "login", choose(slow));
        CountDownLatch linkHeld = new CountDownLatch(1);
        api.holds.put(LINK + slow.id, linkHeld);
        AtomicReference<ServerPreConnectEvent> first = new AtomicReference<>();
        Thread gate = new Thread(() -> first.set(release(slow)));
        gate.start();
        Fakes.await("slow release: the first at the link check", () -> api.count(LINK + slow.id) == 1);
        ServerPreConnectEvent again = release(slow);
        assertEq("slow release: the re-sent one denied at once", "denied", allowedTo(again));
        linkHeld.countDown();
        gate.join();
        api.holds.remove(LINK + slow.id);
        assertEq("slow release: the first goes to the lobby", "lobby", allowedTo(first.get()));
        assertEq("slow release: one link check", 1, api.count(LINK + slow.id));
        assertEq("slow release: woken once", 1, api.count("POST " + SERVERS + "upsilon/wake"));
        assertEq("slow release: told once", 1, count(slow.messages, "Starting « upsilon »"));
        assertEq("slow release: the next release authorized again", "lobby", allowedTo(release(slow)));
        router.onDisconnect(new DisconnectEvent(slow.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // A second entry while the first is still waking the server is told to hold on.
        int queued = router.waitingCount();
        Fakes.FakePlayer eager = player(null, true);
        eager.current = lobby;
        String omegaWake = "POST " + SERVERS + "omega/wake";
        CountDownLatch wakeHeld = new CountDownLatch(1);
        api.holds.put(omegaWake, wakeHeld);
        router.enqueueFromMenu(eager.player, "omega");
        Fakes.await("eager: the first entry waking", () -> api.count(omegaWake) == 1);
        router.enqueueFromCommand(eager.player, "omega");
        assertEq("eager: the second told to hold on", true, eager.said("Still working on your last request"));
        wakeHeld.countDown();
        api.holds.remove(omegaWake);
        Fakes.await("eager: queued", () -> router.waitingCount() == queued + 1);
        Thread.sleep(200); // let anything wrongly submitted land too
        assertEq("eager: woken once", 1, api.count(omegaWake));
        assertEq("eager: one link check", 1, api.count(LINK + eager.id));

        // Queued, a click for the same server is answered from the queue.
        router.enqueueFromMenu(eager.player, "OMEGA");
        assertEq("eager: told it is waiting", true, eager.said("You're already waiting for « omega »"));
        Thread.sleep(200);
        assertEq("eager: still one link check", 1, api.count(LINK + eager.id));
        assertEq("eager: still woken once", 1, api.count(omegaWake));
        assertEq("eager: told it is starting once", 1, count(eager.messages, "Starting « omega »"));
        router.onDisconnect(new DisconnectEvent(eager.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // An entry the full call pool turns away leaves nothing behind to block the next.
        CountDownLatch busy = new CountDownLatch(1);
        Runnable parked = () -> {
            try {
                busy.await(5, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        };
        // A thread that starts late frees a queue slot, so fill again until the pool still refuses after settling.
        do {
            while (plugin.async(parked)) {
                // next slot
            }
            Thread.sleep(50);
        } while (plugin.async(parked));
        Fakes.FakePlayer turned = player(null, true);
        turned.current = lobby;
        router.enqueueFromCommand(turned.player, "omega");
        assertEq("pool full: told", true, turned.said("The network is busy right now"));
        busy.countDown();
        Fakes.await("pool drained", () -> plugin.async(() -> { }));
        router.enqueueFromCommand(turned.player, "omega");
        Fakes.await("pool drained: queued", () -> router.waitingCount() == queued + 1);
        assertEq("pool drained: not told to hold on", false, turned.said("Still working"));
        router.onDisconnect(new DisconnectEvent(turned.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // A tick still polling the old target keeps the wait its player has meanwhile started for another server.
        Fakes.FakePlayer switcher = player(null, true);
        switcher.current = lobby;
        router.enqueueFromCommand(switcher.player, "omega");
        Fakes.await("switcher: queued", () -> router.waitingCount() == queued + 1);
        String omegaStatus = "GET " + SERVERS + "omega/status";
        int polls = api.count(omegaStatus);
        CountDownLatch pollHeld = new CountDownLatch(1);
        api.holds.put(omegaStatus, pollHeld);
        api.ready.put("omega", true);
        Thread tick = new Thread(router::tick);
        tick.start();
        Fakes.await("switcher: omega being polled", () -> api.count(omegaStatus) == polls + 1);
        Fakes.await("switcher: queued for zeta", () -> {
            router.enqueueFromCommand(switcher.player, "zeta");
            return switcher.said("You're already waiting for « zeta »");
        });
        pollHeld.countDown();
        tick.join();
        api.holds.remove(omegaStatus);
        api.ready.put("omega", false);
        assertEq("switcher: still waiting for zeta", queued + 1, router.waitingCount());
        assertEq("switcher: not moved to omega", 0, switcher.connects.size());
        router.onDisconnect(new DisconnectEvent(switcher.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // A server chosen while an earlier dial is still connecting keeps its wait, and the older wait ends with that dial.
        Fakes.FakePlayer hopper = player(null, true);
        hopper.current = lobby;
        router.enqueueFromCommand(hopper.player, "zeta");
        Fakes.await("hopper: queued for zeta", () -> router.waitingCount() == queued + 1);
        preConnect(hopper, beta);
        Fakes.await("hopper: queued for omega", () -> {
            router.enqueueFromCommand(hopper.player, "omega");
            return hopper.said("You're already waiting for « omega »");
        });
        router.onServerConnected(new ServerConnectedEvent(hopper.player, beta, lobby));
        assertEq("hopper: still waiting for omega", queued + 1, router.waitingCount());
        preConnect(hopper, beta);
        router.onServerConnected(new ServerConnectedEvent(hopper.player, beta, lobby));
        assertEq("hopper: a wait older than the dial ends with it", queued, router.waitingCount());
        router.onDisconnect(new DisconnectEvent(hopper.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        // A start request that outlives its connection leaves the player's next connection out of the queue.
        Fakes.FakePlayer quitter = player(null, true);
        quitter.current = lobby;
        int wakes = api.count(omegaWake);
        CountDownLatch staleHeld = new CountDownLatch(1);
        api.holds.put(omegaWake, staleHeld);
        router.enqueueFromCommand(quitter.player, "omega");
        Fakes.await("quitter: omega being woken", () -> api.count(omegaWake) == wakes + 1);
        router.onDisconnect(new DisconnectEvent(quitter.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));
        Fakes.FakePlayer rejoined = new Fakes.FakePlayer(net, quitter.name, quitter.id);
        rejoined.current = beta;
        staleHeld.countDown();
        api.holds.remove(omegaWake);
        Fakes.await("quitter: the wake answered", () -> quitter.said("Starting « omega »"));
        Thread.sleep(200); // let anything wrongly queued land too
        assertEq("quitter: the next connection waits for nothing", queued, router.waitingCount());
    }

    // The lobby is a system server, so it is not among the servers /felis go knows.
    private static void backToLobby() {
        Fakes.FakePlayer back = player(null, true);
        back.current = beta;
        router.toLobby(back.player);
        assertEq("from a server: moved to the lobby", List.of("lobby"), List.copyOf(back.connects));
        assertEq("from a server: nothing asked of felis-api", 0, api.count(LINK + back.id));

        Fakes.FakePlayer there = player(null, true);
        there.current = lobby;
        router.toLobby(there.player);
        assertEq("in the lobby: told", true, there.said("You're already in the lobby."));
        assertEq("in the lobby: no move", 0, there.connects.size());

        Fakes.FakePlayer between = player(null, true);
        router.toLobby(between.player);
        assertEq("on no server yet: moved to the lobby", List.of("lobby"), List.copyOf(between.connects));

        // A wait survives the trip: the queue parks players in the lobby anyway.
        Fakes.FakePlayer waiter = player(null, true);
        waiter.current = beta;
        int before = router.waitingCount();
        router.enqueueFromCommand(waiter.player, "zeta");
        Fakes.await("waiter queued", () -> router.waitingCount() == before + 1);
        router.toLobby(waiter.player);
        assertEq("waiting: moved to the lobby", List.of("lobby"), List.copyOf(waiter.connects));
        assertEq("waiting: still queued", before + 1, router.waitingCount());
        router.onDisconnect(new DisconnectEvent(waiter.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));

        Fakes.FakePlayer full = player(null, true);
        full.current = beta;
        full.refusals.put("lobby", "Server is full");
        router.toLobby(full.player);
        Fakes.await("lobby refused: told", () -> full.said("Couldn't connect you to « lobby ». Reason: Server is full"));

        // The lobby gets one dial: it is no queue target, and the player can ask again.
        Fakes.FakePlayer cut = player(null, true);
        cut.current = beta;
        cut.connectThrows = true;
        int queued = router.waitingCount();
        router.toLobby(cut.player);
        assertEq("lobby unreachable: told", true, cut.said("Couldn't connect you to « lobby ». Please try again."));
        assertEq("lobby unreachable: not queued", queued, router.waitingCount());
    }

    // Without a lobby the release itself picks the exit, and the login space leads nowhere else.
    private static void noLobby(FelisApiClient client) {
        WaitingRouter withLobby = router;
        router = new WaitingRouter(net.proxy, log.logger, client, reg, plugin, "login", "");
        try {
            reg.refresh(servers(true));

            Fakes.FakePlayer ready = signedIn("beta.mc.test");
            gated(ready);
            router.releaseFromLogin(ready.player);
            Fakes.await("no lobby: released", () -> !ready.connects.isEmpty());
            assertEq("no lobby: a ready target is reached straight from login", List.of("beta"),
                    List.copyOf(ready.connects));

            Fakes.FakePlayer sleeper = player("kappa.mc.test", true);
            choose(sleeper);
            gated(sleeper);
            int wakes = api.count("POST " + SERVERS + "kappa/wake");
            router.releaseFromLogin(sleeper.player);
            Fakes.await("no lobby: queued", () -> router.waitingCount() == 1);
            assertEq("no lobby: the target is woken", wakes + 1, api.count("POST " + SERVERS + "kappa/wake"));
            assertEq("no lobby: the player waits in login", 0, sleeper.connects.size());
            router.releaseFromLogin(sleeper.player);
            assertEq("no lobby: the gate's repeats wake nothing more", wakes + 1, api.count("POST " + SERVERS + "kappa/wake"));
            api.ready.put("kappa", true);
            router.tick();
            assertEq("no lobby: moved in once it is up", List.of("kappa"), List.copyOf(sleeper.connects));

            Fakes.FakePlayer stray = player(null, true);
            stray.current = login;
            assertEq("no lobby: login leads nowhere the router did not pick", "denied", allowedTo(preConnect(stray, beta)));
            assertEq("no lobby: told", true, stray.said("may only release players to their own server"));

            Fakes.FakePlayer nowhere = player(null, true);
            choose(nowhere);
            gated(nowhere);
            router.releaseFromLogin(nowhere.player);
            Fakes.await("no lobby: an address without a server ends the connection", () -> nowhere.disconnectedWith != null);
            assertEq("no lobby: told to use the server's address", true,
                    nowhere.disconnectedWith.contains("reconnect using the server's own address"));

            Fakes.FakePlayer asker = player(null, true);
            asker.current = beta;
            router.toLobby(asker.player);
            assertEq("no lobby: /lobby explains", true, asker.said("This platform has no lobby."));
            assertEq("no lobby: /lobby moves nobody", 0, asker.connects.size());
        } finally {
            router = withLobby;
            reg.refresh(servers(true));
        }

        try {
            router.setEntryPolicy(new EntryPolicy(false, Mode.DOMAIN, "", true, OfflineAction.WAKE, WaitingSpace.LOGIN, ""));
            Fakes.FakePlayer ready = signedIn("beta.mc.test");
            gated(ready);
            router.releaseFromLogin(ready.player);
            Fakes.await("disabled lobby: released straight to server", () -> !ready.connects.isEmpty());
            assertEq("disabled lobby: skips lobby and connects to beta", List.of("beta"), List.copyOf(ready.connects));

            Fakes.FakePlayer asker = player(null, true);
            asker.current = beta;
            router.toLobby(asker.player);
            assertEq("disabled lobby: /lobby explains", true, asker.said("This platform has no lobby."));
            assertEq("disabled lobby: /lobby moves nobody", 0, asker.connects.size());
        } finally {
            router.setEntryPolicy(EntryPolicy.legacy());
        }
    }

    private static void disconnectAndRelease() {
        // Leaving the proxy drops the queue entry.
        Fakes.FakePlayer leaver = player(null, true);
        leaver.current = lobby;
        int before = router.waitingCount();
        router.enqueueFromCommand(leaver.player, "zeta");
        Fakes.await("leaver queued", () -> router.waitingCount() == before + 1);
        // Velocity refuses a second login of the same account and still fires its DisconnectEvent.
        Fakes.FakePlayer second = new Fakes.FakePlayer(net, leaver.name, leaver.id);
        net.players.put(leaver.id, leaver.player);
        router.onDisconnect(new DisconnectEvent(second.player, DisconnectEvent.LoginStatus.CONFLICTING_LOGIN));
        assertEq("a refused second login leaves the first one's wait alone", before + 1, router.waitingCount());
        router.onDisconnect(new DisconnectEvent(leaver.player, DisconnectEvent.LoginStatus.SUCCESSFUL_LOGIN));
        assertEq("disconnect drops the entry", before, router.waitingCount());

        // The login gate's release asks Velocity for the lobby.
        Fakes.FakePlayer released = player(null, true);
        router.releaseFromLogin(released.player);
        assertEq("release connects to the lobby", List.of("lobby"), List.copyOf(released.connects));

        // Discard refused remembered targets so login retries do not repeat the same backend rejection.
        Fakes.FakePlayer banned = signedIn("beta.mc.test");
        gated(banned);
        banned.refusals.put("beta", "You are banned from this server");
        router.releaseFromLogin(banned.player);
        assertEq("refused target: tried, then the lobby", List.of("beta", "lobby"), List.copyOf(banned.connects));
        assertEq("refused target: told why", true, banned.said(
                "« beta » turned you away, so you're in the lobby instead. Reason: You are banned from this server"));
        assertEq("refused target: forgotten", "lobby", allowedTo(release(banned)));

        // A lobby that refuses is the gate's to retry: one attempt, no release loop.
        Fakes.FakePlayer bounced = player(null, true);
        gated(bounced);
        bounced.refusals.put("lobby", "Server is full");
        router.releaseFromLogin(bounced.player);
        assertEq("refused lobby: one attempt", List.of("lobby"), List.copyOf(bounced.connects));
        assertEq("refused lobby: nothing said", 0, bounced.messages.size());
        assertEq("refused lobby: logged", 1, log.count("WARN", "login release for " + bounced.id + " did not land"));

        net.remove("lobby");
        Fakes.FakePlayer early = player(null, true);
        router.releaseFromLogin(early.player);
        assertEq("no lobby yet: nothing sent", 0, early.connects.size());
        assertEq("no lobby yet: logged", 1, log.count("WARN", "login release for " + early.id + " but the lobby"));
        Fakes.FakePlayer asker = player(null, true);
        asker.current = beta;
        router.toLobby(asker.player);
        assertEq("no lobby: told", true, asker.said("The lobby is unavailable right now."));
        assertEq("no lobby: no move", 0, asker.connects.size());

        // With no login gate registered a host-routed player is turned away.
        net.remove("login");
        Fakes.FakePlayer stranded = player("beta.mc.test", true);
        PlayerChooseInitialServerEvent e = new PlayerChooseInitialServerEvent(stranded.player, null);
        run(router.onChooseInitialServer(e));
        assertEq("no login: no initial server", false, e.getInitialServer().isPresent());
        assertEq("no login: disconnected with a reason", "The Felis login gate is unavailable. Please reconnect shortly.",
                stranded.disconnectedWith);
    }

    private static Fakes.FakePlayer player(String host, boolean linked) {
        int n = nextPlayer++;
        Fakes.FakePlayer p = new Fakes.FakePlayer(net, "player" + n, n);
        p.virtualHost = host;
        if (linked) {
            api.linked.add(p.id);
        }
        return p;
    }

    // Connects a player who starts in the login space and links the account there.
    private static Fakes.FakePlayer signedIn(String host) {
        Fakes.FakePlayer p = player(host, false);
        assertEq(host + ": login first", "login", choose(p));
        api.linked.add(p.id);
        return p;
    }

    // choose fires PlayerChooseInitialServerEvent with login preset, as Velocity does, and returns where the player will land.
    private static String choose(Fakes.FakePlayer p) {
        PlayerChooseInitialServerEvent e = new PlayerChooseInitialServerEvent(p.player, login);
        run(router.onChooseInitialServer(e));
        return e.getInitialServer().map(s -> s.getServerInfo().getName()).orElse(null);
    }

    // release is the login gate asking to move the player to the lobby, with the router's async part run to completion and the player landed.
    private static ServerPreConnectEvent release(Fakes.FakePlayer p) {
        p.current = login;
        ServerPreConnectEvent e = preConnect(p, lobby);
        if (e.getResult().isAllowed()) {
            p.current = e.getResult().getServer().orElse(lobby);
        }
        return e;
    }

    // kicked is a backend connection ending with this reason, as Velocity reports it.
    private static KickedFromServerEvent.ServerKickResult kicked(Fakes.FakePlayer p, RegisteredServer from, Component reason) {
        KickedFromServerEvent e = new KickedFromServerEvent(p.player, from, reason, false,
                KickedFromServerEvent.Notify.create(Component.empty()));
        run(router.onKickedFromServer(e));
        p.current = null;
        return e.getResult();
    }

    // gated runs every connection request the player makes through the router's pre-connect check, as the proxy does.
    private static void gated(Fakes.FakePlayer p) {
        p.current = login;
        p.preConnect = target -> {
            ServerPreConnectEvent e = preConnect(p, target);
            return e.getResult().isAllowed() ? e.getResult().getServer().orElse(target) : null;
        };
    }

    private static ServerPreConnectEvent preConnect(Fakes.FakePlayer p, RegisteredServer target) {
        ServerPreConnectEvent e = new ServerPreConnectEvent(p.player, target, p.current);
        run(router.onServerPreConnect(e));
        return e;
    }

    // run carries out what a listener left to Velocity's event threads.
    private static void run(EventTask task) {
        if (task == null) {
            return;
        }
        task.execute(new Continuation() {
            @Override
            public void resume() {
            }

            @Override
            public void resumeWithException(Throwable t) {
                throw new AssertionError("event task failed", t);
            }
        });
    }

    private static String allowedTo(ServerPreConnectEvent e) {
        if (!e.getResult().isAllowed()) {
            return "denied";
        }
        return e.getResult().getServer().map(s -> s.getServerInfo().getName()).orElse(null);
    }

    private static int count(List<String> lines, String part) {
        int n = 0;
        synchronized (lines) {
            for (String l : lines) {
                if (l.contains(part)) {
                    n++;
                }
            }
        }
        return n;
    }

    private static ServerView view(String name, boolean ready, String addr) {
        api.ready.put(name, ready);
        if (addr != null) {
            api.address.put(name, addr);
        }
        return ServerView.fromJson(Map.of("name", name, "subdomain", name, "ready", ready,
                "endpointMode", ready ? "direct" : "fallback", "endpointAddress", ready ? addr : "login"));
    }

    private static void assertEq(String what, Object want, Object got) {
        if (want == null ? got != null : !want.equals(got)) {
            throw new AssertionError(what + ": got " + got + ", want " + want);
        }
        checks++;
    }
}
