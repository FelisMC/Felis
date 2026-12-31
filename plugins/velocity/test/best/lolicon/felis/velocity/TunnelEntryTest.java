package best.lolicon.felis.velocity;

import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.MinecraftSessionHandler;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.netty.MinecraftDecoder;
import com.velocitypowered.proxy.protocol.netty.MinecraftEncoder;
import io.netty.buffer.Unpooled;
import io.netty.channel.Channel;
import io.netty.channel.ChannelInitializer;
import io.netty.channel.embedded.EmbeddedChannel;

import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.HexFormat;

// Runs against the Velocity build the proxy image ships, whose internals the plugin relies on.
public final class TunnelEntryTest {
    // Version 2 of the PROXY protocol for 203.0.113.9:51820 connecting to 198.51.100.7:25565 over TCP.
    private static final byte[] HEADER = HexFormat.of().parseHex(
            "0d0a0d0a000d0a515549540a" + "21" + "11" + "000c" + "cb007109" + "c6336407" + "ca6c" + "63dd");

    private TunnelEntryTest() {
    }

    public static void main(String[] args) {
        MinecraftConnection[] opened = new MinecraftConnection[1];
        EmbeddedChannel tunnel = new EmbeddedChannel(TunnelEntry.behindTunnel(players(opened)));
        tunnel.writeInbound(Unpooled.wrappedBuffer(HEADER));
        InetSocketAddress seen = (InetSocketAddress) opened[0].getRemoteAddress();
        check("the player keeps the address the tunnel names", seen.getAddress().getHostAddress().equals("203.0.113.9"));
        check("and the port", seen.getPort() == 51820);

        EmbeddedChannel bare = new EmbeddedChannel(TunnelEntry.behindTunnel(players(opened)));
        boolean refused = false;
        try {
            bare.writeInbound(Unpooled.copiedBuffer("GET / HTTP/1.1\r\n\r\n", StandardCharsets.US_ASCII));
        } catch (RuntimeException e) {
            refused = true;
        }
        check("a connection without the header is refused", refused || !bare.isOpen());
        System.out.println("TunnelEntryTest OK (3 checks)");
    }

    private static ChannelInitializer<Channel> players(MinecraftConnection[] opened) {
        return new ChannelInitializer<>() {
            @Override
            protected void initChannel(Channel channel) {
                opened[0] = new MinecraftConnection(channel, null);
                channel.pipeline()
                        .addLast(Connections.MINECRAFT_DECODER, new MinecraftDecoder(ProtocolUtils.Direction.SERVERBOUND))
                        .addLast(Connections.MINECRAFT_ENCODER, new MinecraftEncoder(ProtocolUtils.Direction.CLIENTBOUND))
                        .addLast(Connections.HANDLER, opened[0]);
                opened[0].setActiveSessionHandler(StateRegistry.HANDSHAKE, new MinecraftSessionHandler() {
                });
            }
        };
    }

    private static void check(String what, boolean ok) {
        if (!ok) {
            throw new AssertionError(what);
        }
    }
}
