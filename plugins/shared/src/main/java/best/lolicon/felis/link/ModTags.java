package best.lolicon.felis.link;

import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** The tags that the mods of all servers define, by registry; the revision names this set of them. */
public record ModTags(String revision, Map<String, List<String>> names) {
    public static final ModTags NONE = new ModTags("", Map.of());

    static ModTags fromJson(Map<?, ?> obj) {
        Map<String, List<String>> names = new HashMap<>();
        if (obj.get("tags") instanceof Map<?, ?> registries) {
            registries.forEach((registry, tags) -> {
                if (registry instanceof String key && tags instanceof List<?> list) {
                    names.put(key, list.stream().filter(String.class::isInstance).map(String.class::cast).toList());
                }
            });
        }
        String revision = Json.text(obj, "revision");
        return new ModTags(revision == null ? "" : revision, Map.copyOf(names));
    }
}
