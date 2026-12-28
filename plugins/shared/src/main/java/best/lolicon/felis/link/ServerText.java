package best.lolicon.felis.link;

/** How a server's name and state read in game, on the proxy and in the lobby alike. */
public final class ServerText {

    private ServerText() {
    }

    /** Returns "display name (ID)", or the one name when there is no display name of its own. */
    public static String label(String displayName, String id) {
        if (displayName == null) {
            return id;
        }
        return displayName.equalsIgnoreCase(id) ? displayName : displayName + " (" + id + ")";
    }

    /** Drops the section sign, which clients read as a colour code and which could hide the ID behind the name. */
    static String plain(String displayName) {
        if (displayName == null) {
            return null;
        }
        String text = displayName.replace("§", "").strip();
        return text.isEmpty() ? null : text;
    }

    /** Returns the lifecycle phase in the player's language. */
    public static String phase(String phase, boolean zh) {
        if (phase == null) {
            return zh ? "未知" : "Unknown";
        }
        switch (phase) {
            case "Running":
                return zh ? "运行中" : "Running";
            case "Starting":
                return zh ? "启动中" : "Starting";
            case "Stopping":
                return zh ? "停止中" : "Stopping";
            case "Stopped":
                return zh ? "已停止" : "Stopped";
            case "Failed":
                return zh ? "启动失败" : "Failed to start";
            case "Hibernating":
                return zh ? "正在休眠" : "Hibernating";
            case "Hibernated":
                return zh ? "已休眠" : "Hibernated";
            default:
                return zh ? "未知" : "Unknown";
        }
    }
}
