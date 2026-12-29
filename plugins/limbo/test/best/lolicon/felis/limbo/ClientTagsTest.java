package best.lolicon.felis.limbo;

import com.loohp.limbo.network.protocol.packets.ClientboundUpdateTagsPacket;
import com.loohp.limbo.registry.RegistryCustom;
import com.loohp.limbo.utils.DataTypeIO;

import net.kyori.adventure.key.Key;
import net.querz.nbt.tag.CompoundTag;
import net.querz.nbt.tag.Tag;

import java.io.ByteArrayInputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

// A client older than 26.2 needs a tag name in every dimension, a newer one needs each tag that a dimension or an item names to arrive.
public final class ClientTagsTest {
    // The tags that the item components of the official 26.4.1 server ask for, and the three of the dimensions.
    private static final Map<String, Integer> NAMED_TAGS = Map.of(
            "minecraft:block", 16 + 3, "minecraft:item", 16, "minecraft:entity_type", 4);

    public static void main(String[] args) throws Exception {
        ClientTags tags = new ClientTags();
        ClientboundUpdateTagsPacket stock = new ClientboundUpdateTagsPacket(RegistryCustom.getRegistries());
        Map<String, Map<String, Integer>> before = sizes(stock);
        Map<String, Map<String, Integer>> after = sizes(tags.complete(stock));
        Map<String, Integer> blocks = new HashMap<>(after.get("minecraft:block"));
        NAMED_TAGS.forEach((registry, count) -> {
            Map<String, Integer> sent = after.remove(registry);
            check(registry + " has every tag that is named: " + sent, sent != null && sent.size() == count);
        });
        check("Limbo sends the banner patterns and damage types that items name",
                after.get("minecraft:banner_pattern").containsKey("minecraft:pattern_item/globe")
                        && after.get("minecraft:damage_type").containsKey("minecraft:bypasses_shield"));
        check("the other tags stay as they were", before.equals(after));
        blocks.values().removeIf(size -> size == 0);

        Map<Key, Tag<?>> dimensions = RegistryCustom.DIMENSION_TYPE.getEntries();
        check("Limbo has the four vanilla dimensions", dimensions.size() == 4);
        Set<String> named = new HashSet<>();
        dimensions.forEach((dimension, type) -> {
            String tag = ((CompoundTag) type).getString("infiniburn");
            check(dimension + " names a tag: " + tag, tag.startsWith("#minecraft:infiniburn_"));
            named.add(tag.substring(1));
        });
        check("exactly the named tags have blocks: " + blocks, blocks.keySet().equals(named));
        check("bedrock burns only in the End: " + blocks,
                blocks.equals(Map.of("minecraft:infiniburn_overworld", 2, "minecraft:infiniburn_nether", 2, "minecraft:infiniburn_end", 3)));
        System.out.println("ClientTagsTest: ok");
    }

    private static Map<String, Map<String, Integer>> sizes(ClientboundUpdateTagsPacket packet) throws IOException {
        DataInputStream in = new DataInputStream(new ByteArrayInputStream(packet.serializePacket()));
        DataTypeIO.readVarInt(in);
        Map<String, Map<String, Integer>> registries = new HashMap<>();
        for (int registry = DataTypeIO.readVarInt(in); registry > 0; registry--) {
            Map<String, Integer> members = new HashMap<>();
            registries.put(DataTypeIO.readString(in, StandardCharsets.UTF_8), members);
            for (int tag = DataTypeIO.readVarInt(in); tag > 0; tag--) {
                String name = DataTypeIO.readString(in, StandardCharsets.UTF_8);
                Set<Integer> ids = new HashSet<>();
                for (int id = DataTypeIO.readVarInt(in); id > 0; id--) {
                    ids.add(DataTypeIO.readVarInt(in));
                }
                members.put(name, ids.size());
            }
        }
        check("the packet ends after its last tag", in.available() == 0);
        return registries;
    }

    private static void check(String what, boolean ok) {
        if (!ok) {
            throw new AssertionError(what);
        }
    }
}
