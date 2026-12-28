package best.lolicon.felis.link;

import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;

// Wake responses are partial, so absent fields become null, false or zero.
public record ServerView(
        String name,
        String displayName, // free text its owner chose; null when there is none
        String subdomain,
        String phase,
        boolean ready, // RCON answers, so the proxy may route here
        String autostartPolicy,
        String desiredState,
        String endpointMode,
        String endpointAddress, // the host[:port] the proxy registers as a backend
        int playersOnline,
        int playersMax,
        boolean legacyForwarding,
        boolean offlineIdentity, // the software takes no forwarding and derives an offline UUID from the name
        int autoRestarts, // pods recreated for starts that timed out
        boolean startGaveUp, // a failed server without it may still retry
        boolean crashStopped, // starts only by its owner or an admin, never by a join
        boolean awaitsResources, // the start waits for free memory or CPU; only the single-server status tells
        boolean retiring) { // waiting to be given up or deleted; refuses every start

    public static ServerView fromJson(Map<?, ?> o) {
        return new ServerView(
                Json.text(o, "name"),
                ServerText.plain(Json.text(o, "displayName")),
                Json.text(o, "subdomain"),
                Json.text(o, "phase"),
                Json.flag(o, "ready"),
                Json.text(o, "autostartPolicy"),
                Json.text(o, "desiredState"),
                Json.text(o, "endpointMode"),
                Json.text(o, "endpointAddress"),
                Json.integer(o, "playersOnline"),
                Json.integer(o, "playersMax"),
                Json.flag(o, "legacyForwarding"),
                o.get("software") instanceof Map<?, ?> software && "none".equals(software.get("forwarding")),
                Json.integer(o, "autoRestarts"),
                Json.flag(o, "startGaveUp"),
                Json.flag(o, "crashStopped"),
                awaitsResources(o),
                o.get("retiring") instanceof Map);
    }

    private static boolean awaitsResources(Map<?, ?> o) {
        if (o.get("hibernation") instanceof Map<?, ?> hibernation && hibernation.get("message") != null) {
            return true;
        }
        return o.get("startup") instanceof Map<?, ?> startup && "scheduling".equals(startup.get("stage"))
                && startup.get("message") instanceof String message
                && (message.contains("Insufficient memory") || message.contains("Insufficient cpu"));
    }

    /** The proxy's single-server status answer leaves retiring out, so it comes from the last full list. */
    public ServerView withListFlags(ServerView listed) {
        return new ServerView(name, displayName, subdomain, phase, ready, autostartPolicy, desiredState, endpointMode,
                endpointAddress, playersOnline, playersMax, legacyForwarding, offlineIdentity, autoRestarts, startGaveUp,
                crashStopped, awaitsResources, listed.retiring);
    }

    /** The name to show where the ID is of no use to the player, such as the multiplayer list. */
    public String title() {
        return displayName == null ? name : displayName;
    }

    /** The name for messages: "display name (ID)", because display names may repeat and commands take the ID. */
    public String label() {
        return ServerText.label(displayName, name);
    }

    /** True when the text is this server's ID or display name, ignoring case. */
    public boolean named(String text) {
        return text.equalsIgnoreCase(name) || text.equalsIgnoreCase(displayName);
    }

    // Skip non-object server entries but reject malformed list envelopes.
    public static List<ServerView> listFromJson(String text) {
        if (Json.parse(text) instanceof Map<?, ?> envelope) {
            return listFrom(envelope);
        }
        throw new IllegalArgumentException("server list: not a JSON object");
    }

    static List<ServerView> listFrom(Map<?, ?> envelope) {
        List<ServerView> out = new ArrayList<>();
        if (envelope.get("servers") instanceof List<?> servers) {
            for (Object entry : servers) {
                if (entry instanceof Map<?, ?> server) {
                    out.add(fromJson(server));
                }
            }
        }
        return out;
    }

    /** listToJson renders views in the envelope {@link #listFromJson(String)} reads back. */
    public static String listToJson(Collection<ServerView> views) {
        StringBuilder b = new StringBuilder("{\"servers\":[");
        boolean first = true;
        for (ServerView v : views) {
            if (!first) {
                b.append(',');
            }
            first = false;
            b.append("{\"ready\":").append(v.ready);
            field(b, "name", v.name);
            field(b, "displayName", v.displayName);
            field(b, "subdomain", v.subdomain);
            field(b, "phase", v.phase);
            field(b, "autostartPolicy", v.autostartPolicy);
            field(b, "desiredState", v.desiredState);
            field(b, "endpointMode", v.endpointMode);
            field(b, "endpointAddress", v.endpointAddress);
            b.append(",\"playersOnline\":").append(v.playersOnline);
            b.append(",\"playersMax\":").append(v.playersMax);
            b.append(",\"legacyForwarding\":").append(v.legacyForwarding);
            if (v.offlineIdentity) {
                b.append(",\"software\":{\"forwarding\":\"none\"}");
            }
            b.append(",\"autoRestarts\":").append(v.autoRestarts);
            b.append(",\"startGaveUp\":").append(v.startGaveUp);
            b.append(",\"crashStopped\":").append(v.crashStopped);
            if (v.retiring) {
                b.append(",\"retiring\":{}");
            }
            b.append('}');
        }
        return b.append("]}").toString();
    }

    private static void field(StringBuilder b, String key, String value) {
        b.append(',').append(Json.quote(key)).append(':').append(value == null ? "null" : Json.quote(value));
    }
}
