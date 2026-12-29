package best.lolicon.felis.limbo;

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
import java.io.Reader;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Names the blocks that burn forever by tag, as vanilla does; clients older than 26.2 refuse the lists Limbo sends. */
public final class InfiniburnTags extends ChannelPacketHandler implements Listener {
    private static final Key HANDLER = Key.key("felis", "infiniburn");
    private static final String FIELD = "infiniburn";
    private static final String BLOCK_IDS = "reports/registries.json";
    private static final Map<String, Key> TAG_OF_DIMENSION = Map.of(
            "overworld", Key.key("infiniburn_overworld"),
            "overworld_caves", Key.key("infiniburn_overworld"),
            "the_nether", Key.key("infiniburn_nether"),
            "the_end", Key.key("infiniburn_end"));

    private final Map<Key, List<RegistryCustom.Tag>> tags = new LinkedHashMap<>();
    private final RegistryCustom blocks;

    InfiniburnTags() throws IOException {
        blocks = new Blocks(tags, blockIds());
        RegistryCustom.DIMENSION_TYPE.getEntries().forEach((dimension, type) -> {
            Key tag = TAG_OF_DIMENSION.get(dimension.value());
            if (tag != null && type instanceof CompoundTag fields && fields.get(FIELD) instanceof ListTag<?> list) {
                tags.put(tag, members(list));
                fields.putString(FIELD, "#" + tag.asString());
            }
        });
    }

    @EventHandler
    public void onConnection(ConnectionEstablishedEvent event) {
        event.getConnection().getChannel().addHandlerAfter(HANDLER, this);
    }

    @Override
    public ChannelPacketWrite write(ChannelPacketWrite write) {
        if (write.getPacket() instanceof ClientboundUpdateTagsPacket packet) {
            write.setPacket(withBlocks(packet));
        }
        return write;
    }

    ClientboundUpdateTagsPacket withBlocks(ClientboundUpdateTagsPacket packet) {
        List<RegistryCustom> registries = new ArrayList<>(packet.getRegistries());
        registries.add(blocks);
        return new ClientboundUpdateTagsPacket(registries);
    }

    private static List<RegistryCustom.Tag> members(ListTag<?> list) {
        List<RegistryCustom.Tag> members = new ArrayList<>();
        list.forEach(block -> members.add(new RegistryCustom.Tag(Key.key(((StringTag) block).getValue()), false)));
        return members;
    }

    private static JsonObject blockIds() throws IOException {
        try (InputStream file = Limbo.class.getClassLoader().getResourceAsStream(BLOCK_IDS)) {
            if (file == null) {
                throw new IOException("this Limbo has no " + BLOCK_IDS);
            }
            Reader reader = new InputStreamReader(file, StandardCharsets.UTF_8);
            return JsonParser.parseReader(reader).getAsJsonObject()
                    .getAsJsonObject("minecraft:block").getAsJsonObject("entries");
        }
    }

    private static final class Blocks extends RegistryCustom {
        private final Map<Key, List<Tag>> tags;
        private final JsonObject ids;

        private Blocks(Map<Key, List<Tag>> tags, JsonObject ids) {
            super(Key.key("block"));
            this.tags = tags;
            this.ids = ids;
        }

        @Override
        public Map<Key, List<Tag>> getTags() {
            return tags;
        }

        @Override
        public int indexOf(Key block) {
            return ids.getAsJsonObject(block.asString()).get("protocol_id").getAsInt();
        }
    }
}
