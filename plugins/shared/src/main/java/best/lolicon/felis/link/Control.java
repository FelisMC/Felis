package best.lolicon.felis.link;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

// Use raw UTF-8 JSON; reject unknown structures while defaulting absent fields safely.
public final class Control {

    /** The plugin-message channel both ends register. */
    public static final String CHANNEL = "felis:control";

    private Control() {
    }

    /** encode renders frame as the channel's raw UTF-8 JSON bytes, writing only the fields its type defines, so a decode round-trip reproduces an equal frame. */
    public static byte[] encode(ControlFrame frame) {
        StringBuilder sb = new StringBuilder(96).append("{\"type\":").append(Json.quote(frame.type()));
        switch (frame.type()) {
            case ControlFrame.WAKE_REQUEST:
            case ControlFrame.CLAIM_REQUEST:
            case ControlFrame.TRANSFER_READY:
                kv(sb, "player", frame.player());
                kv(sb, "server", frame.server());
                break;
            case ControlFrame.STATUS_QUERY:
                kv(sb, "server", frame.server());
                break;
            case ControlFrame.STATUS_UPDATE:
                kv(sb, "server", frame.server());
                if (frame.displayName() != null) {
                    kv(sb, "displayName", frame.displayName());
                }
                kv(sb, "phase", frame.phase());
                kvBool(sb, "ready", frame.ready());
                kvInt(sb, "playersOnline", frame.playersOnline());
                kvInt(sb, "playersMax", frame.playersMax());
                kvBool(sb, "claimable", frame.claimable());
                break;
            case ControlFrame.ERROR:
                kv(sb, "code", frame.code());
                kv(sb, "message", frame.message());
                // server is written only when the refusal concerns one server.
                if (frame.server() != null) {
                    kv(sb, "server", frame.server());
                }
                break;
            case ControlFrame.LIST_REQUEST:
                break;
            case ControlFrame.LIST_UPDATE:
                kvList(sb, "servers", frame.servers());
                if (!frame.access().isEmpty()) {
                    kvList(sb, "access", frame.access());
                }
                break;
            case ControlFrame.LOGIN_RELEASE:
                kv(sb, "player", frame.player());
                break;
            default:
                throw new IllegalArgumentException("control: cannot encode unknown frame type '" + frame.type() + "'");
        }
        sb.append('}');
        return sb.toString().getBytes(StandardCharsets.UTF_8);
    }

    // Malformed, missing-type, and unknown-type frames throw IllegalArgumentException.
    public static ControlFrame decode(byte[] data) {
        Object root;
        try {
            root = Json.parse(new String(data, StandardCharsets.UTF_8));
        } catch (IllegalArgumentException e) {
            throw new IllegalArgumentException("control: malformed frame", e);
        }
        if (!(root instanceof Map<?, ?> o)) {
            throw new IllegalArgumentException("control: frame is not a JSON object");
        }
        String type = Json.text(o, "type");
        if (type == null) {
            throw new IllegalArgumentException("control: frame missing 'type'");
        }
        switch (type) {
            case ControlFrame.WAKE_REQUEST:
                return ControlFrame.wakeRequest(Json.text(o, "player"), Json.text(o, "server"));
            case ControlFrame.CLAIM_REQUEST:
                return ControlFrame.claimRequest(Json.text(o, "player"), Json.text(o, "server"));
            case ControlFrame.STATUS_QUERY:
                return ControlFrame.statusQuery(Json.text(o, "server"));
            case ControlFrame.STATUS_UPDATE:
                return ControlFrame.statusUpdate(Json.text(o, "server"), Json.text(o, "displayName"), Json.text(o, "phase"),
                        Json.flag(o, "ready"), Json.integer(o, "playersOnline"), Json.integer(o, "playersMax"),
                        Json.flag(o, "claimable"));
            case ControlFrame.TRANSFER_READY:
                return ControlFrame.transferReady(Json.text(o, "player"), Json.text(o, "server"));
            case ControlFrame.ERROR:
                return ControlFrame.error(Json.text(o, "code"), Json.text(o, "message"), Json.text(o, "server"));
            case ControlFrame.LIST_REQUEST:
                return ControlFrame.listRequest();
            case ControlFrame.LIST_UPDATE:
                return listUpdate(o);
            case ControlFrame.LOGIN_RELEASE:
                return ControlFrame.loginRelease(Json.text(o, "player"));
            default:
                throw new IllegalArgumentException("control: unknown frame type '" + type + "'");
        }
    }

    private static void kv(StringBuilder sb, String key, String value) {
        sb.append(",\"").append(key).append("\":").append(value == null ? "null" : Json.quote(value));
    }

    private static void kvList(StringBuilder sb, String key, List<String> values) {
        sb.append(",\"").append(key).append("\":[");
        for (int i = 0; i < values.size(); i++) {
            if (i > 0) {
                sb.append(',');
            }
            sb.append(Json.quote(values.get(i)));
        }
        sb.append(']');
    }

    private static void kvBool(StringBuilder sb, String key, boolean value) {
        sb.append(",\"").append(key).append("\":").append(value);
    }

    private static void kvInt(StringBuilder sb, String key, int value) {
        sb.append(",\"").append(key).append("\":").append(value);
    }

    // "access" is read by the same index as "servers", so a skipped name takes its verdict with it.
    private static ControlFrame listUpdate(Map<?, ?> o) {
        List<String> names = new ArrayList<>();
        List<String> access = new ArrayList<>();
        List<?> rawNames = o.get("servers") instanceof List<?> l ? l : List.of();
        List<?> rawAccess = o.get("access") instanceof List<?> l ? l : List.of();
        for (int i = 0; i < rawNames.size(); i++) {
            if (rawNames.get(i) instanceof String name) {
                names.add(name);
                access.add(i < rawAccess.size() && rawAccess.get(i) instanceof String v ? v : "");
            }
        }
        return ControlFrame.listUpdate(names, access);
    }
}
