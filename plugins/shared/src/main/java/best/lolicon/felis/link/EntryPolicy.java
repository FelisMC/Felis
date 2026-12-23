package best.lolicon.felis.link;

import java.util.Locale;
import java.util.Map;

/** Owner-selected entry routing; authentication remains the proxy's responsibility. */
public record EntryPolicy(boolean useLobby, Mode mode, String defaultServer, boolean requireAccountLink,
                          OfflineAction offlineAction, WaitingSpace waitingSpace, String fallbackServer) {

    public enum Mode { LOBBY, DIRECT, DOMAIN }

    public enum OfflineAction { WAKE, FALLBACK, DISCONNECT }

    public enum WaitingSpace { LOGIN, LOBBY }

    public static EntryPolicy legacy() {
        return new EntryPolicy(true, Mode.DOMAIN, "", true, OfflineAction.WAKE, WaitingSpace.LOBBY, "");
    }

    static EntryPolicy fromJson(Map<?, ?> data) throws LinkException {
        return new EntryPolicy(
                data.get("useLobby") == null || flag(data, "useLobby"),
                choice(Mode.class, data, "mode"),
                name(data, "defaultServer"),
                flag(data, "requireAccountLink"),
                choice(OfflineAction.class, data, "offlineAction"),
                choice(WaitingSpace.class, data, "waitingSpace"),
                name(data, "fallbackServer"));
    }

    private static <E extends Enum<E>> E choice(Class<E> type, Map<?, ?> data, String key) throws LinkException {
        for (E value : type.getEnumConstants()) {
            if (value.name().toLowerCase(Locale.ROOT).equals(data.get(key))) {
                return value;
            }
        }
        throw invalid(key);
    }

    private static boolean flag(Map<?, ?> data, String key) throws LinkException {
        if (data.get(key) instanceof Boolean value) {
            return value;
        }
        throw invalid(key);
    }

    private static String name(Map<?, ?> data, String key) {
        String value = Json.text(data, key);
        return value == null ? "" : value;
    }

    private static LinkException invalid(String key) {
        return new LinkException(503, "entry_policy_unavailable", "Invalid player entry policy: " + key);
    }
}
