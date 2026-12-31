package best.lolicon.felis.velocity;

import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.ServerChannelInitializerHolder;
import io.netty.channel.Channel;
import io.netty.channel.ChannelInitializer;
import io.netty.handler.codec.haproxy.HAProxyMessageDecoder;

import java.net.InetSocketAddress;

/** Takes the players of a tunnel on a port of their own, where a PROXY header names the address each one connects from. */
final class TunnelEntry {
    private TunnelEntry() {
    }

    static void open(ProxyServer proxy, int port) throws ReflectiveOperationException {
        ConnectionManager connections = (ConnectionManager) BackendLogins.connectionManager().get(proxy);
        ServerChannelInitializerHolder holder = connections.getServerChannelInitializer();
        ChannelInitializer<Channel> players = holder.get();
        // The proxy opens a port with the initializer it holds at that moment.
        holder.set(behindTunnel(players));
        try {
            connections.bind(new InetSocketAddress(port));
        } finally {
            holder.set(players);
        }
    }

    static ChannelInitializer<Channel> behindTunnel(ChannelInitializer<Channel> players) {
        return new ChannelInitializer<>() {
            @Override
            protected void initChannel(Channel channel) {
                channel.pipeline().addLast(players);
                channel.pipeline().addFirst(new HAProxyMessageDecoder());
            }
        };
    }
}
