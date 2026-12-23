package best.lolicon.felis.link;

import java.util.Map;

/** One server as the lobby menu shows it; a claimable server has no owner yet. */
public record MenuStatus(String name, String phase, boolean ready, int playersOnline, int playersMax, boolean claimable) {

    static MenuStatus fromJson(Map<?, ?> o) {
        return new MenuStatus(
                Json.text(o, "name"),
                Json.text(o, "phase"),
                Json.flag(o, "ready"),
                Json.integer(o, "playersOnline"),
                Json.integer(o, "playersMax"),
                Json.flag(o, "claimable"));
    }
}
