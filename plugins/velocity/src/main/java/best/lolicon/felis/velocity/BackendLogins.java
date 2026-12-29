package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.event.PostOrder;
import com.velocitypowered.api.event.connection.LoginEvent;
import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.proxy.VelocityServer;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.PlayerDataForwarding;
import com.velocitypowered.proxy.connection.backend.LoginSessionHandler;
import com.velocitypowered.proxy.connection.backend.VelocityServerConnection;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.BackendChannelInitializerHolder;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.VelocityConnectionEvent;
import com.velocitypowered.proxy.protocol.packet.DisconnectPacket;
import com.velocitypowered.proxy.protocol.packet.HandshakePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginSuccessPacket;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.ByteBufUtil;
import io.netty.buffer.Unpooled;
import io.netty.channel.Channel;
import io.netty.channel.ChannelDuplexHandler;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelInitializer;
import io.netty.channel.ChannelPipeline;
import io.netty.channel.ChannelPromise;
import io.netty.util.ReferenceCountUtil;
import net.kyori.adventure.text.Component;

import java.lang.reflect.Field;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.function.BiConsumer;
import java.util.function.Function;
import java.util.function.Supplier;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Signs players in to backends: gives each the identity it takes, and lets the mods of its client negotiate. */
final class BackendLogins extends ChannelDuplexHandler {
    static final String VIA_DECODER = "via-decoder";
    static final String VIA_ENCODER = "via-encoder";

    private static final int MOJANG_UUID_VERSION = 4; // the platform gives accounts of other services version 3
    private static final int KEY_OFFSET = 1 + 16 + 8; // packet id, session id, expiry
    // The length and DER header of a 2048-bit RSA key identify the packet, whose id changes between protocol versions.
    private static final byte[] KEY_HEADER = HexFormat.of().parseHex("a60230820122300d06092a864886f70d01010105000382010f00");
    // How Forge of 1.13 to 1.20.1 and NeoForge of 1.20.2 mark the address they connect to; Velocity itself passes on other marks.
    private static final List<String> FORGE_MARKS = List.of("\0FML2\0", "\0FML3\0", "\0FML3");
    // Forge's own mark since Minecraft 26.4, in place of which Velocity passes on the one of earlier versions.
    private static final Pattern FORGE_PROPERTY = Pattern.compile("[?&]FORGE=(\\d*)");
    private static final String FORGE_CHANNEL = "fml:loginwrapper";
    private static final String LIBRARY_QUERY = ":early_registration"; // of Fabric API and Quilt, which take no answer as well

    private enum Identity {
        SIGNED, // Velocity's modern forwarding, which the backend asks for
        HANDSHAKE, // BungeeCord's, inside the handshake address
        NAME // none: the backend derives an offline UUID from the name
    }

    private final Supplier<byte[]> secret;
    private final Function<String, ServerView> servers;
    private final Function<String, ProtocolVersion> versions;
    private final Spaces spaces;
    private final BiConsumer<Player, String> reconnect;
    private final Field informationForwarded;
    private Identity identity = Identity.SIGNED;
    private boolean asked; // the backend was given the signed profile, which one with forwarding set up by hand asks for too
    private boolean keyRefused; // Mojang signs chat keys only for its own UUIDs, and a backend disconnects a player whose key it cannot verify
    private boolean missed; // a mod on the backend got no answer, which the client could have given during its own login

    BackendLogins(Supplier<byte[]> secret, Function<String, ServerView> servers, Function<String, ProtocolVersion> versions,
                  Spaces spaces, BiConsumer<Player, String> reconnect, Field informationForwarded) {
        this.secret = secret;
        this.servers = servers;
        this.versions = versions;
        this.spaces = spaces;
        this.reconnect = reconnect;
        this.informationForwarded = informationForwarded;
    }

    /** reconnect ends the connection of a player who can enter the named server only right after connecting. */
    static void install(ProxyServer proxy, Object plugin, Function<String, ServerView> servers,
                        Function<String, ProtocolVersion> versions, Spaces spaces,
                        BiConsumer<Player, String> reconnect) throws ReflectiveOperationException {
        Field informationForwarded = informationForwarded();
        Supplier<byte[]> secret = () -> ((VelocityServer) proxy).getConfiguration().getForwardingSecret();
        BackendChannelInitializerHolder holder =
                ((ConnectionManager) connectionManager().get(proxy)).getBackendChannelInitializer();
        ChannelInitializer<Channel> stock = holder.get();
        holder.set(new ChannelInitializer<>() {
            @Override
            protected void initChannel(Channel channel) {
                channel.pipeline().addLast(stock,
                        new BackendLogins(secret, servers, versions, spaces, reconnect, informationForwarded));
            }
        });
        proxy.getEventManager().register(plugin, LoginEvent.class, PostOrder.LAST, event -> HeldLogin.hold(event.getPlayer()));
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
            handshake.setServerAddress(identity == Identity.HANDSHAKE
                    ? bungeeCordAddress(backend)
                    : markedAddress(handshake.getServerAddress(), backend.getPlayer()));
            new Queries(backend).insert(ctx.pipeline());
        }
        // Mojang signs the key for the online UUID, so a backend that derived an offline one refuses it.
        if (identity == Identity.NAME && msg instanceof ServerLoginPacket login) {
            login.setPlayerKey(null);
        }
        if (keyRefused && msg instanceof ByteBuf packet && isChatSession(packet)) {
            ReferenceCountUtil.release(packet);
            promise.trySuccess();
            return;
        }
        super.write(ctx, msg, promise);
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) throws Exception {
        MinecraftConnection connection = connection(ctx);
        if (!(msg instanceof ServerLoginSuccessPacket)
                || !(connection.getActiveSessionHandler() instanceof LoginSessionHandler login)
                || !(connection.getAssociation() instanceof VelocityServerConnection backend)) {
            ctx.fireChannelRead(msg);
            return;
        }
        keyRefused = !asked && identity == Identity.NAME
                || backend.getPlayer().getUniqueId().version() != MOJANG_UUID_VERSION;
        if (!keyRefused) {
            ctx.pipeline().remove(this);
        }
        if (!asked && identity == Identity.SIGNED) {
            ctx.fireChannelRead(DisconnectPacket.create(Component.translatable("velocity.error.modern-forwarding-failed"),
                    connection.getProtocolVersion(), StateRegistry.LOGIN));
            return;
        }
        informationForwarded.setBoolean(login, true); // only a proxy set to modern forwarding reads it
        ctx.fireChannelRead(msg); // for clients of 26.4 this adds the decompression, which goes ahead of what follows
        String server = backend.getServerInfo().getName();
        ProtocolVersion client = connection.getProtocolVersion();
        ProtocolVersion spoken = versions.apply(server);
        CommandTrees.watch(ctx.pipeline(), client);
        ConfigurationPings.watch(ctx.pipeline(), client, spoken);
        if (!spaces.contains(server)) {
            return;
        }
        Map<String, List<String>> modTags = spaces.modTags().get().names();
        SpaceTags.watch(ctx.pipeline(), client, spoken, server.equals(spaces.login()), modTags);
        SpaceEntries.watch(ctx.pipeline(), client, spoken, modTags);
        NeoForgeGreeting.prepare(ctx, backend.getPlayer());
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
        return PlayerDataForwarding.createLegacyForwardingAddress(host, address(player), player.getGameProfile());
    }

    private static String address(Player player) {
        return player.getRemoteAddress().getAddress().getHostAddress().replaceFirst("%.*", "");
    }

    private static String markedAddress(String address, Player player) {
        Matcher property = FORGE_PROPERTY.matcher(player.getRawVirtualHost().orElse(""));
        return property.find()
                ? address.split("\0", 2)[0] + "?FORGE=" + property.group(1)
                : address + forgeMark(player);
    }

    static String forgeMark(Player player) {
        String address = player.getRawVirtualHost().orElse("");
        return FORGE_MARKS.stream().filter(address::contains).findFirst().orElse("");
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

    /** Answers the backend's login queries ahead of Via, which declines them all for clients older than 1.13. */
    private final class Queries extends ChannelInboundHandlerAdapter {
        private final VelocityServerConnection backend;

        Queries(VelocityServerConnection backend) {
            this.backend = backend;
        }

        void insert(ChannelPipeline pipeline) {
            pipeline.addBefore(codec(pipeline, VIA_DECODER, Connections.MINECRAFT_DECODER), null, this);
        }

        private static String codec(ChannelPipeline pipeline, String via, String velocity) {
            return pipeline.get(via) == null ? velocity : via;
        }

        @Override
        public void userEventTriggered(ChannelHandlerContext ctx, Object event) {
            ctx.fireUserEventTriggered(event); // Via first moves its own handlers behind the decompression
            if (event == VelocityConnectionEvent.COMPRESSION_ENABLED) {
                ctx.pipeline().remove(this);
                new Queries(backend).insert(ctx.pipeline());
            }
        }

        @Override
        public void channelRead(ChannelHandlerContext ctx, Object msg) {
            int id = msg instanceof ByteBuf packet && packet.isReadable() ? packet.getByte(packet.readerIndex()) : -1;
            if (id == HeldLogin.SUCCESS) {
                ctx.pipeline().remove(this);
            }
            if (id == HeldLogin.QUERY && answered(ctx.channel(), ((ByteBuf) msg).slice())) {
                ReferenceCountUtil.release(msg);
                return;
            }
            if (id == HeldLogin.REFUSAL && missed) {
                ReferenceCountUtil.release(msg);
                reconnect.accept(backend.getPlayer(), backend.getServerInfo().getName());
                return;
            }
            ctx.fireChannelRead(msg);
        }

        private boolean answered(Channel channel, ByteBuf in) {
            ProtocolUtils.readVarInt(in);
            int id = ProtocolUtils.readVarInt(in);
            byte[] query = ByteBufUtil.getBytes(in);
            String about = ProtocolUtils.readString(in);
            ConnectedPlayer player = backend.getPlayer();
            if (PlayerDataForwarding.CHANNEL.equals(about)) {
                asked = true;
                answer(channel, id, Unpooled.wrappedBuffer(Unpooled.copyBoolean(true), signedProfile(player, in)));
                return true;
            }
            HeldLogin client = HeldLogin.of(player.getConnection().getChannel());
            if (client != null && client.ask(id, query, reply -> answer(channel, id, Unpooled.wrappedBuffer(reply)))) {
                return true;
            }
            boolean forge = FORGE_CHANNEL.equals(about);
            if (forge && !forgeMark(player).isEmpty()) {
                reconnect.accept(player, backend.getServerInfo().getName());
                return true;
            }
            missed |= !forge && !about.endsWith(LIBRARY_QUERY) && HeldLogin.want(player);
            return false;
        }

        private ByteBuf signedProfile(ConnectedPlayer player, ByteBuf in) {
            int version = in.readableBytes() == 1 ? in.readByte() : PlayerDataForwarding.MODERN_DEFAULT;
            return PlayerDataForwarding.createForwardingData(secret.get(), address(player), player.getProtocolVersion(),
                    player.getGameProfile(), player.getIdentifiedKey(), version);
        }

        private static void answer(Channel channel, int id, ByteBuf body) {
            if (!channel.isActive()) {
                body.release();
                return;
            }
            ByteBuf packet = channel.alloc().ioBuffer(body.readableBytes() + 6);
            ProtocolUtils.writeVarInt(packet, HeldLogin.ANSWER);
            ProtocolUtils.writeVarInt(packet, id);
            packet.writeBytes(body);
            body.release();
            ChannelPipeline pipeline = channel.pipeline();
            pipeline.context(codec(pipeline, VIA_ENCODER, Connections.MINECRAFT_ENCODER)).writeAndFlush(packet);
        }
    }
}
