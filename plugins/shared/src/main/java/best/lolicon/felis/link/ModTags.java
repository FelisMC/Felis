package best.lolicon.felis.link;

import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** What the mods of all servers define: tags under tags/item, registry entries under trim_material; the revision names this set. */
public record ModTags(String revision, Map<String, List<String>> names) {
    public static final ModTags NONE = new ModTags("", Map.of());

    static ModTags fromJson(Map<?, ?> obj) {
        Map<String, List<String>> names = new HashMap<>();
        if (obj.get("tags") instanceof Map<?, ?> folders) {
            folders.forEach((folder, defined) -> {
                if (folder instanceof String key && defined instanceof List<?> list) {
                    names.put(key, list.stream().filter(String.class::isInstance).map(String.class::cast).toList());
                }
            });
        }
        String revision = Json.text(obj, "revision");
        return new ModTags(revision == null ? "" : revision, Map.copyOf(names));
    }
}
