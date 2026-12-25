package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.proxy.VelocityServer;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.PlayerDataForwarding;
import com.velocitypowered.proxy.connection.backend.LoginSessionHandler;
import com.velocitypowered.proxy.connection.backend.VelocityServerConnection;
import com.velocitypowered.proxy.network.BackendChannelInitializerHolder;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.protocol.packet.HandshakePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginSuccessPacket;
import io.netty.buffer.ByteBuf;
import io.netty.channel.Channel;
import io.netty.channel.ChannelDuplexHandler;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInitializer;
import io.netty.channel.ChannelPromise;
import io.netty.util.ReferenceCountUtil;

import java.lang.reflect.Field;
import java.util.HexFormat;
import java.util.function.Function;

/** Admits players to backends that never ask the proxy who they are; under modern forwarding Velocity itself ends those logins. */
final class BackendLogins extends ChannelDuplexHandler {
    private static final int KEY_OFFSET = 1 + 16 + 8; // packet id, session id, expiry
    // The length and DER header of a 2048-bit RSA key identify the packet, whose id changes between protocol versions.
    private static final byte[] KEY_HEADER = HexFormat.of().parseHex("a60230820122300d06092a864886f70d01010105000382010f00");

    private enum Identity {
        SIGNED, // Velocity's modern forwarding, which the backend asks for
        HANDSHAKE, // BungeeCord's, inside the handshake address
        NAME // none: the backend derives an offline UUID from the name
    }

    private final Function<String, ServerView> servers;
    private final Field informationForwarded;
    private Identity identity = Identity.SIGNED;

    BackendLogins(Function<String, ServerView> servers, Field informationForwarded) {
        this.servers = servers;
        this.informationForwarded = informationForwarded;
    }

    static void install(ProxyServer proxy, Function<String, ServerView> servers) throws ReflectiveOperationException {
        Field informationForwarded = informationForwarded();
        BackendChannelInitializerHolder holder =
                ((ConnectionManager) connectionManager().get(proxy)).getBackendChannelInitializer();
        ChannelInitializer<Channel> stock = holder.get();
        holder.set(new ChannelInitializer<>() {
            @Override
            protected void initChannel(Channel channel) {
                channel.pipeline().addLast(stock, new BackendLogins(servers, informationForwarded));
            }
        });
    }

    static Field connectionManager() throws NoSuchFieldException {
        return opened(VelocityServer.class.getDeclaredField("cm"));
    }

    static Field informationForwarded() throws NoSuchFieldException {
        return opened(LoginSessionHandler.class.getDeclaredField("informationForwarded"));
    }

    private static Field opened(Field field) {
        field.setAccessible(true);
        return field;
    }

    @Override
    public void write(ChannelHandlerContext ctx, Object msg, ChannelPromise promise) throws Exception {
        if (msg instanceof HandshakePacket handshake
                && connection(ctx).getAssociation() instanceof VelocityServerConnection backend) {
            identity = identityOn(servers.apply(backend.getServerInfo().getName()));
            if (identity == Identity.HANDSHAKE) {
                handshake.setServerAddress(bungeeCordAddress(backend));
            }
        }
        // Mojang signs the key for the online UUID, so a backend that derived an offline one refuses it.
        if (identity == Identity.NAME && msg instanceof ServerLoginPacket login) {
            login.setPlayerKey(null);
        }
        if (identity == Identity.NAME && msg instanceof ByteBuf packet && isChatSession(packet)) {
            ReferenceCountUtil.release(packet);
            promise.trySuccess();
            return;
        }
        super.write(ctx, msg, promise);
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) throws Exception {
        if (msg instanceof ServerLoginSuccessPacket) {
            boolean unasked = admit(connection(ctx));
            if (!unasked || identity == Identity.HANDSHAKE) {
                ctx.pipeline().remove(this);
            }
        }
        ctx.fireChannelRead(msg);
    }

    /** admit returns false when the backend asked for the signed profile, which one with forwarding set up by hand does too. */
    private boolean admit(MinecraftConnection connection) throws IllegalAccessException {
        if (identity == Identity.SIGNED || !(connection.getActiveSessionHandler() instanceof LoginSessionHandler login)
                || informationForwarded.getBoolean(login)) {
            return false;
        }
        informationForwarded.setBoolean(login, true);
        return true;
    }

    private static Identity identityOn(ServerView server) {
        if (server == null) {
            return Identity.SIGNED;
        }
        if (server.legacyForwarding()) {
            return Identity.HANDSHAKE;
        }
        return server.offlineIdentity() ? Identity.NAME : Identity.SIGNED;
    }

    private static String bungeeCordAddress(VelocityServerConnection backend) {
        Player player = backend.getPlayer();
        String host = player.getVirtualHost().orElseGet(() -> backend.getServerInfo().getAddress()).getHostString();
        String address = player.getRemoteAddress().getAddress().getHostAddress().replaceFirst("%.*", "");
        return PlayerDataForwarding.createLegacyForwardingAddress(host, address, player.getGameProfile());
    }

    private static MinecraftConnection connection(ChannelHandlerContext ctx) {
        return ctx.pipeline().get(MinecraftConnection.class);
    }

    private static boolean isChatSession(ByteBuf packet) {
        int key = packet.readerIndex() + KEY_OFFSET;
        if (packet.writerIndex() < key + KEY_HEADER.length) {
            return false;
        }
        for (int i = 0; i < KEY_HEADER.length; i++) {
            if (packet.getByte(key + i) != KEY_HEADER[i]) {
                return false;
            }
        }
        return true;
    }
}
