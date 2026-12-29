package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.proxy.protocol.ProtocolUtils.Direction;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.KeepAlivePacket;
import com.velocitypowered.proxy.protocol.packet.config.FinishedUpdatePacket;
import io.netty.buffer.ByteBuf;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelPipeline;

/** Answers a server's keep-alives in the configuration phase for clients without one: ViaBackwards loses the answers of most, and Paper then disconnects them. */
final class ConfigurationPings extends ChannelInboundHandlerAdapter {
    private final int keepAlive;
    private final int finish;

    private ConfigurationPings(int keepAlive, int finish) {
        this.keepAlive = keepAlive;
        this.finish = finish;
    }

    /** Call with the connection to a server that has just admitted the player. */
    static void watch(ChannelPipeline pipeline, ProtocolVersion client, ProtocolVersion server) {
        if (client.noLessThan(ProtocolVersion.MINECRAFT_1_20_2) || server.lessThan(ProtocolVersion.MINECRAFT_1_20_2)
                || pipeline.get(BackendLogins.VIA_DECODER) == null) {
            return;
        }
        var packets = StateRegistry.CONFIG.getProtocolRegistry(Direction.CLIENTBOUND, server);
        pipeline.addBefore(BackendLogins.VIA_DECODER, null, new ConfigurationPings(
                packets.getPacketId(new KeepAlivePacket()), packets.getPacketId(FinishedUpdatePacket.INSTANCE)));
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) {
        int id = msg instanceof ByteBuf packet && packet.isReadable() ? packet.getByte(packet.readerIndex()) : -1;
        if (id == keepAlive) {
            ctx.pipeline().context(BackendLogins.VIA_ENCODER).writeAndFlush(msg); // the answer has the same bytes
            return;
        }
        if (id == finish) {
            ctx.pipeline().remove(this);
        }
        ctx.fireChannelRead(msg);
    }
}
