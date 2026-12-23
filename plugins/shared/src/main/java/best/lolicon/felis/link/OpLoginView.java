package best.lolicon.felis.link;

import java.time.Instant;
import java.time.format.DateTimeParseException;
import java.util.Map;

/** A pending operator sign-in as its approver sees it: text the API did not record is "", an unknown start time null. */
public record OpLoginView(String username, String email, String clientIp, String userAgent, Instant createdAt) {

    static OpLoginView fromJson(Map<?, ?> o) {
        return new OpLoginView(text(o, "username"), text(o, "email"), text(o, "client_ip"), text(o, "user_agent"),
                instant(text(o, "created_at")));
    }

    private static String text(Map<?, ?> o, String key) {
        String value = Json.text(o, key);
        return value == null ? "" : value;
    }

    private static Instant instant(String text) {
        try {
            return Instant.parse(text);
        } catch (DateTimeParseException e) {
            return null;
        }
    }
}
