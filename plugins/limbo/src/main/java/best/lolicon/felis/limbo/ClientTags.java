package best.lolicon.felis.limbo;

import com.google.gson.JsonArray;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import com.loohp.limbo.Limbo;
import com.loohp.limbo.events.EventHandler;
import com.loohp.limbo.events.Listener;
import com.loohp.limbo.events.connection.ConnectionEstablishedEvent;
import com.loohp.limbo.network.ChannelPacketHandler;
import com.loohp.limbo.network.ChannelPacketWrite;
import com.loohp.limbo.network.protocol.packets.ClientboundUpdateTagsPacket;
import com.loohp.limbo.registry.RegistryCustom;

import net.kyori.adventure.key.Key;
import net.querz.nbt.tag.CompoundTag;
import net.querz.nbt.tag.ListTag;
import net.querz.nbt.tag.StringTag;

import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Adds the tags that Limbo leaves out: before 26.2 dimensions name the blocks that burn forever by tag, and from 26.4 on every tag that a vanilla item names must exist. */
public final class ClientTags extends ChannelPacketHandler implements Listener {
    private static final Key HANDLER = Key.key("felis", "tags");
    private static final String BLOCK = "block";
    private static final String INFINIBURN = "infiniburn";
    private static final String BLOCK_IDS = "reports/registries.json";
    private static final String REQUIRED_TAGS = "required-tags.json";
    private static final Map<String, Key> INFINIBURN_OF_DIMENSION = Map.of(
            "overworld", Key.key("infiniburn_overworld"),
            "overworld_caves", Key.key("infiniburn_overworld"),
            "the_nether", Key.key("infiniburn_nether"),
            "the_end", Key.key("infiniburn_end"));

    private final List<RegistryCustom> added = new ArrayList<>();

    ClientTags() throws IOException {
        JsonObject blockIds = json(Limbo.class.getClassLoader(), BLOCK_IDS)
                .getAsJsonObject("minecraft:block").getAsJsonObject("entries");
        json(ClientTags.class.getClassLoader(), REQUIRED_TAGS).asMap().forEach((registry, names) -> {
            Map<Key, List<RegistryCustom.Tag>> tags = empty(names.getAsJsonArray());
            if (registry.equals(BLOCK)) {
                nameInfiniburn(tags);
            }
            added.add(new TagsOnly(registry, tags, blockIds));
        });
    }

    @EventHandler
    public void onConnection(ConnectionEstablishedEvent event) {
        event.getConnection().getChannel().addHandlerAfter(HANDLER, this);
    }

    @Override
    public ChannelPacketWrite write(ChannelPacketWrite write) {
        if (write.getPacket() instanceof ClientboundUpdateTagsPacket packet) {
            write.setPacket(complete(packet));
        }
        return write;
    }

    ClientboundUpdateTagsPacket complete(ClientboundUpdateTagsPacket packet) {
        List<RegistryCustom> registries = new ArrayList<>(packet.getRegistries());
        registries.addAll(added);
        return new ClientboundUpdateTagsPacket(registries);
    }

    private static Map<Key, List<RegistryCustom.Tag>> empty(JsonArray names) {
        Map<Key, List<RegistryCustom.Tag>> tags = new LinkedHashMap<>();
        names.forEach(name -> tags.put(Key.key(name.getAsString()), List.of()));
        return tags;
    }

    private static void nameInfiniburn(Map<Key, List<RegistryCustom.Tag>> blockTags) {
        RegistryCustom.DIMENSION_TYPE.getEntries().forEach((dimension, type) -> {
            Key tag = INFINIBURN_OF_DIMENSION.get(dimension.value());
            if (tag != null && type instanceof CompoundTag fields && fields.get(INFINIBURN) instanceof ListTag<?> list) {
                blockTags.put(tag, members(list));
                fields.putString(INFINIBURN, "#" + tag.asString());
            }
        });
    }

    private static List<RegistryCustom.Tag> members(ListTag<?> list) {
        List<RegistryCustom.Tag> members = new ArrayList<>();
        list.forEach(block -> members.add(new RegistryCustom.Tag(Key.key(((StringTag) block).getValue()), false)));
        return members;
    }

    private static JsonObject json(ClassLoader source, String path) throws IOException {
        try (InputStream file = source.getResourceAsStream(path)) {
            if (file == null) {
                throw new IOException(path + " is missing");
            }
            return JsonParser.parseReader(new InputStreamReader(file, StandardCharsets.UTF_8)).getAsJsonObject();
        }
    }

    private static final class TagsOnly extends RegistryCustom {
        private final Map<Key, List<Tag>> tags;
        private final JsonObject blockIds;

        private TagsOnly(String registry, Map<Key, List<Tag>> tags, JsonObject blockIds) {
            super(Key.key(registry));
            this.tags = tags;
            this.blockIds = blockIds;
        }

        @Override
        public Map<Key, List<Tag>> getTags() {
            return tags;
        }

        @Override
        public int indexOf(Key block) {
            return blockIds.getAsJsonObject(block.asString()).get("protocol_id").getAsInt();
        }
    }
}
