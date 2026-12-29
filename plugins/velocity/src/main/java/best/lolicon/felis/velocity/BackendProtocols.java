package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.plugin.PluginContainer;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import org.slf4j.Logger;

import java.lang.reflect.Method;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;

/** Tells ViaVersion which protocol a backend speaks as soon as it is up; ViaVersion itself asks once a minute and guesses until then. */
final class BackendProtocols {
    private static final long ANSWER_WAIT_MILLIS = 1_000L;
    private static final long GIVE_UP_NANOS = TimeUnit.SECONDS.toNanos(15);

    interface Converter {
        void serverSpeaks(String serverName, int protocol);
    }

    private final Converter converter; // null without ViaVersion: every client then has to match the backend anyway
    private final Map<String, CompletableFuture<Boolean>> lookups = new ConcurrentHashMap<>();
    private final Map<String, Long> firstAsked = new ConcurrentHashMap<>();
    private final Map<String, ProtocolVersion> spoken = new ConcurrentHashMap<>();

    BackendProtocols(Converter converter) {
        this.converter = converter;
    }

    static BackendProtocols of(ProxyServer proxy, Logger log) {
        return new BackendProtocols(proxy.getPluginManager().getPlugin("viaversion")
                .flatMap(PluginContainer::getInstance)
                .map(via -> viaVersion(via, log))
                .orElse(null));
    }

    private static Converter viaVersion(Object via, Logger log) {
        try {
            Object service = via.getClass().getMethod("protocolDetectorService").invoke(via);
            Method set = service.getClass().getMethod("setProtocolVersion", String.class, int.class);
            return (serverName, protocol) -> {
                try {
                    set.invoke(service, serverName, protocol);
                } catch (ReflectiveOperationException e) {
                    log.warn("Felis: ViaVersion refused the protocol of {}: {}", serverName, e.toString());
                }
            };
        } catch (ReflectiveOperationException e) {
            log.warn("Felis: this ViaVersion does not take backend protocols, so joins right after a start may fail: {}",
                    e.toString());
            return null;
        }
    }

    /** learn asks a backend that is up for its protocol, once until {@link #forget}. */
    CompletableFuture<Boolean> learn(RegisteredServer server) {
        if (converter == null) {
            return CompletableFuture.completedFuture(true);
        }
        String name = server.getServerInfo().getName();
        CompletableFuture<Boolean> answer = new CompletableFuture<>();
        CompletableFuture<Boolean> earlier = lookups.putIfAbsent(name, answer);
        if (earlier != null) {
            return earlier;
        }
        firstAsked.putIfAbsent(name, System.nanoTime());
        server.ping()
                .thenAccept(ping -> {
                    int protocol = ping.getVersion().getProtocol();
                    spoken.put(name, ProtocolVersion.getProtocolVersion(protocol));
                    converter.serverSpeaks(name, protocol);
                })
                .whenComplete((done, err) -> {
                    if (err != null) {
                        lookups.remove(name, answer);
                    }
                    answer.complete(err == null);
                });
        return answer;
    }

    /** settled blocks briefly; a backend that stays silent for {@link #GIVE_UP_NANOS} is dialled regardless. */
    boolean settled(RegisteredServer server) {
        if (learn(server).copy().completeOnTimeout(false, ANSWER_WAIT_MILLIS, TimeUnit.MILLISECONDS).join()) {
            return true;
        }
        Long since = firstAsked.get(server.getServerInfo().getName());
        return since != null && System.nanoTime() - since > GIVE_UP_NANOS;
    }

    /** spokenBy is UNKNOWN for a backend that has not answered yet. */
    ProtocolVersion spokenBy(String serverName) {
        return spoken.getOrDefault(serverName, ProtocolVersion.UNKNOWN);
    }

    /** forget drops what is known about a backend that went down. */
    void forget(String serverName) {
        lookups.remove(serverName);
        firstAsked.remove(serverName);
        spoken.remove(serverName);
    }
}
