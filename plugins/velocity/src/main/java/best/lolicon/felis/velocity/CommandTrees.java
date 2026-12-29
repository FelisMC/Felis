package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.ProtocolUtils.Direction;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.AvailableCommandsPacket;
import io.netty.buffer.ByteBuf;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelPipeline;

/** Passes on, as it is, a server's command tree with argument types unknown to Velocity, which would close the connection over it. */
final class CommandTrees extends ChannelInboundHandlerAdapter {
    private final ProtocolVersion version;
    private final int id;

    private CommandTrees(ProtocolVersion version, int id) {
        this.version = version;
        this.id = id;
    }

    /** Call with the connection to a server, once that has set up its compression. */
    static void watch(ChannelPipeline pipeline, ProtocolVersion version) {
        var packets = StateRegistry.PLAY.getProtocolRegistry(Direction.CLIENTBOUND, version);
        AvailableCommandsPacket tree = new AvailableCommandsPacket();
        if (packets.containsPacket(tree)) {
            pipeline.addBefore(Connections.MINECRAFT_DECODER, null, new CommandTrees(version, packets.getPacketId(tree)));
        }
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) {
        ChannelHandlerContext from = msg instanceof ByteBuf packet && isTree(ctx, packet) && !readable(packet)
                ? ctx.pipeline().context(Connections.MINECRAFT_DECODER)
                : ctx;
        from.fireChannelRead(msg);
    }

    private boolean isTree(ChannelHandlerContext ctx, ByteBuf packet) {
        return packet.isReadable() && packet.getByte(packet.readerIndex()) == id
                && ctx.pipeline().get(MinecraftConnection.class).getState() == StateRegistry.PLAY;
    }

    private boolean readable(ByteBuf packet) {
        ByteBuf tree = packet.duplicate();
        ProtocolUtils.readVarInt(tree);
        try {
            new AvailableCommandsPacket().decode(tree, Direction.CLIENTBOUND, version);
            return !tree.isReadable();
        } catch (RuntimeException e) {
            return false;
        }
    }
}
