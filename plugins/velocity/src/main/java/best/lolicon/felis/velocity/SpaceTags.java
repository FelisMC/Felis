package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.ProtocolUtils.Direction;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.config.FinishedUpdatePacket;
import com.velocitypowered.proxy.protocol.packet.config.TagsUpdatePacket;
import io.netty.buffer.ByteBuf;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelPipeline;
import io.netty.util.ReferenceCountUtil;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Lets clients with mods into a server without them: some versions disconnect when a tag that a mod names is missing. */
final class SpaceTags extends ChannelInboundHandlerAdapter {
    private static final int[] NOTHING = {};

    private final ProtocolVersion server;
    private final int tags;
    private final int finish;
    private final Map<String, List<String>> added; // null drops the packet

    private SpaceTags(ProtocolVersion server, Map<String, List<String>> added) {
        var packets = StateRegistry.CONFIG.getProtocolRegistry(Direction.CLIENTBOUND, server);
        this.server = server;
        this.tags = packets.getPacketId(new TagsUpdatePacket());
        this.finish = packets.getPacketId(FinishedUpdatePacket.INSTANCE);
        this.added = added;
    }

    /** Call with the connection to a server that has just admitted the player; bare marks one whose world needs no tags. */
    static void watch(ChannelPipeline pipeline, ProtocolVersion client, ProtocolVersion server, boolean bare,
                      Map<String, List<String>> modTags) {
        boolean comparesList = client.noLessThan(ProtocolVersion.MINECRAFT_1_16) && client.lessThan(ProtocolVersion.MINECRAFT_1_18_2);
        boolean looksUpNames = client.noLessThan(ProtocolVersion.MINECRAFT_26_1);
        if (!comparesList && !looksUpNames || server.lessThan(ProtocolVersion.MINECRAFT_1_20_2)
                || pipeline.get(BackendLogins.VIA_DECODER) == null) {
            return;
        }
        // The clients that compare the list do so only when one arrives.
        pipeline.addBefore(BackendLogins.VIA_DECODER, null, new SpaceTags(server, comparesList && bare ? null : modTags));
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) {
        int id = msg instanceof ByteBuf packet && packet.isReadable() ? packet.getByte(packet.readerIndex()) : -1;
        if (id == finish) {
            ctx.pipeline().remove(this);
        }
        if (id != tags) {
            ctx.fireChannelRead(msg);
            return;
        }
        try {
            if (added != null) {
                ctx.fireChannelRead(completed(ctx, (ByteBuf) msg));
            }
        } finally {
            ReferenceCountUtil.release(msg);
        }
    }

    private ByteBuf completed(ChannelHandlerContext ctx, ByteBuf in) {
        ProtocolUtils.readVarInt(in);
        Map<String, Map<String, int[]>> registries = new LinkedHashMap<>();
        for (int left = ProtocolUtils.readVarInt(in); left > 0; left--) {
            String registry = ProtocolUtils.readString(in);
            Map<String, int[]> members = new LinkedHashMap<>();
            for (int tag = ProtocolUtils.readVarInt(in); tag > 0; tag--) {
                members.put(ProtocolUtils.readString(in), ProtocolUtils.readVarIntArray(in));
            }
            added.getOrDefault("tags/" + registry.replaceFirst("^minecraft:", ""), List.of())
                    .forEach(name -> members.putIfAbsent(name, NOTHING));
            registries.put(registry, members);
        }
        ByteBuf out = ctx.alloc().ioBuffer();
        ProtocolUtils.writeVarInt(out, tags);
        new TagsUpdatePacket(registries).encode(out, Direction.CLIENTBOUND, server);
        return out;
    }
}
