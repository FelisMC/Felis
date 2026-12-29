package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ModTags;

import java.util.function.Supplier;

/** Felis' own servers, which run without mods and admit clients that have some; modTags are those of all other servers. */
record Spaces(String login, String lobby, Supplier<ModTags> modTags) {
    boolean contains(String server) {
        return server.equals(login) || server.equals(lobby);
    }
}
