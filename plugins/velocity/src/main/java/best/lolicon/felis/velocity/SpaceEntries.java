package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.ProtocolUtils.Direction;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.config.FinishedUpdatePacket;
import com.velocitypowered.proxy.protocol.packet.config.KnownPacksPacket;
import com.velocitypowered.proxy.protocol.packet.config.RegistrySyncPacket;
import io.netty.buffer.ByteBuf;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelPipeline;
import io.netty.util.ReferenceCountUtil;
import net.kyori.adventure.nbt.BinaryTagIO;

import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/** Lets clients with mods into a server without them: from 26.1 on they disconnect when a registry entry that a mod names is missing. */
final class SpaceEntries extends ChannelInboundHandlerAdapter {
    private final ProtocolVersion client;
    private final int question;
    private final int answer;
    private final int entries;
    private final int finish;
    private final Map<String, List<String>> added;

    private SpaceEntries(ProtocolVersion client, ProtocolVersion server, Map<String, List<String>> added) {
        var packets = StateRegistry.CONFIG.getProtocolRegistry(Direction.CLIENTBOUND, client);
        this.client = client;
        this.question = packets.getPacketId(new KnownPacksPacket());
        this.answer = StateRegistry.CONFIG.getProtocolRegistry(Direction.SERVERBOUND, server).getPacketId(new KnownPacksPacket());
        this.entries = packets.getPacketId(new RegistrySyncPacket());
        this.finish = packets.getPacketId(FinishedUpdatePacket.INSTANCE);
        this.added = added;
    }

    /** Call with the connection to a server that has just admitted the player. */
    static void watch(ChannelPipeline pipeline, ProtocolVersion client, ProtocolVersion server, Map<String, List<String>> modTags) {
        if (client.lessThan(ProtocolVersion.MINECRAFT_26_1) || server.lessThan(ProtocolVersion.MINECRAFT_1_20_5)
                || pipeline.get(BackendLogins.VIA_DECODER) == null
                || modTags.keySet().stream().allMatch(folder -> folder.startsWith("tags/"))) {
            return;
        }
        // Behind Via, which sends registries of its own.
        pipeline.addAfter(BackendLogins.VIA_DECODER, null, new SpaceEntries(client, server, modTags));
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) {
        int id = msg instanceof ByteBuf packet && packet.isReadable() ? packet.getByte(packet.readerIndex()) : -1;
        if (id == finish) {
            ctx.pipeline().remove(this);
        }
        if (id != question && id != entries) {
            ctx.fireChannelRead(msg);
            return;
        }
        try {
            if (id == entries) {
                ctx.fireChannelRead(completed(ctx, (ByteBuf) msg));
                return;
            }
            // Without a data pack in common, the server sends every entry with its content, which the added ones copy.
            ByteBuf none = ctx.alloc().ioBuffer();
            ProtocolUtils.writeVarInt(none, answer);
            ProtocolUtils.writeVarInt(none, 0);
            ctx.pipeline().context(BackendLogins.VIA_ENCODER).writeAndFlush(none);
        } finally {
            ReferenceCountUtil.release(msg);
        }
    }

    private ByteBuf completed(ChannelHandlerContext ctx, ByteBuf in) {
        int start = in.readerIndex();
        ProtocolUtils.readVarInt(in);
        String registry = ProtocolUtils.readString(in);
        List<String> names = added.getOrDefault(registry.replaceFirst("^minecraft:", ""), List.of());
        int count = ProtocolUtils.readVarInt(in);
        int first = in.readerIndex();
        Set<String> present = new HashSet<>();
        ByteBuf content = null;
        for (int left = names.isEmpty() ? 0 : count; left > 0; left--) {
            String name = ProtocolUtils.readString(in);
            present.add(name.contains(":") ? name : "minecraft:" + name);
            if (in.readBoolean()) {
                int from = in.readerIndex();
                ProtocolUtils.readBinaryTag(in, client, BinaryTagIO.unlimitedReader());
                content = in.slice(from, in.readerIndex() - from);
            }
        }
        List<String> missing = names.stream().filter(name -> !present.contains(name)).toList();
        if (content == null || missing.isEmpty()) {
            return in.readerIndex(start).retain();
        }
        ByteBuf out = ctx.alloc().ioBuffer();
        ProtocolUtils.writeVarInt(out, entries);
        ProtocolUtils.writeString(out, registry);
        ProtocolUtils.writeVarInt(out, count + missing.size());
        out.writeBytes(in, first, in.readerIndex() - first);
        for (String name : missing) {
            ProtocolUtils.writeString(out, name);
            out.writeBoolean(true).writeBytes(content.duplicate());
        }
        return out;
    }
}
