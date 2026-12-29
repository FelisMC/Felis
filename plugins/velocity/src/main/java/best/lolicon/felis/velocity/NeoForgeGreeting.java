package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.packet.PluginMessagePacket;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.Unpooled;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelPipeline;
import io.netty.util.ReferenceCountUtil;

import java.util.ArrayDeque;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Queue;
import java.util.Set;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;

/** Negotiates mods with a NeoForge client in place of a server without NeoForge, whose first packets would make the client leave. */
final class NeoForgeGreeting extends ChannelInboundHandlerAdapter {
    static final String REGISTER = "neoforge:register";
    static final String NETWORK = "neoforge:network";
    static final String CONFIG_FILE = "neoforge:config_file";

    private static final String BRAND = "neoforge";
    // The kind of settings that a server sends to its clients has had both names.
    private static final List<String> SYNCED_SETTINGS = List.of("-server.toml", "-synced.toml");
    private static final int PHASES = 2; // configuration and play
    private static final int PATIENCE_SECONDS = 3;

    private final ConnectedPlayer player;
    private final boolean keyed;
    private final Client client = new Client();
    private final Queue<Object> held = new ArrayDeque<>();
    private ChannelHandlerContext server;
    private Future<?> patience;

    private NeoForgeGreeting(ConnectedPlayer player) {
        this.player = player;
        this.keyed = player.getProtocolVersion().noLessThan(ProtocolVersion.MINECRAFT_1_20_5);
    }

    /** Call once Velocity has handled the server's admission of the player; its connection is the one of the context. */
    static void prepare(ChannelHandlerContext server, ConnectedPlayer player) {
        // A client with an address mark negotiates during its login instead.
        if (player.getProtocolVersion().noLessThan(ProtocolVersion.MINECRAFT_1_20_3) && BackendLogins.forgeMark(player).isEmpty()) {
            server.pipeline().addBefore(Connections.HANDLER, null, new NeoForgeGreeting(player));
        }
    }

    // Velocity reads nothing from the server until the client is in the configuration phase.
    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) {
        held.add(msg);
        if (patience != null) {
            return;
        }
        server = ctx;
        patience = ctx.executor().schedule(this::end, PATIENCE_SECONDS, TimeUnit.SECONDS);
        player.getConnection().getChannel().pipeline().addBefore(Connections.HANDLER, null, client);
        if (player.getClientBrand() != null) {
            greet();
        }
    }

    private void greet() {
        if (!BRAND.equals(player.getClientBrand())) {
            end();
            return;
        }
        send(REGISTER, Unpooled.wrappedBuffer(new byte[keyed ? 1 : PHASES]));
    }

    private void end() {
        server.pipeline().remove(this);
    }

    @Override
    public void handlerRemoved(ChannelHandlerContext ctx) {
        if (patience == null) {
            return;
        }
        patience.cancel(false);
        ChannelPipeline own = player.getConnection().getChannel().pipeline();
        if (own.context(client) != null) {
            own.remove(client);
        }
        for (Object msg = held.poll(); msg != null; msg = held.poll()) {
            if (ctx.channel().isActive()) {
                ctx.fireChannelRead(msg);
            } else {
                ReferenceCountUtil.release(msg);
            }
        }
        ctx.fireChannelReadComplete();
    }

    /** Accepts every channel the client lists, so that none of its mods misses one. */
    private void accept(ByteBuf listed) {
        ByteBuf accepted = Unpooled.buffer();
        Set<String> channels = new LinkedHashSet<>();
        int phases = keyed ? copyVarInt(listed, accepted) : PHASES;
        for (int phase = 0; phase < phases; phase++) {
            if (keyed) {
                copyVarInt(listed, accepted);
            }
            int count = copyVarInt(listed, accepted);
            for (int i = 0; i < count; i++) {
                channels.add(copyChannel(listed, accepted));
            }
        }
        send(NETWORK, accepted);
        if (keyed && channels.contains(CONFIG_FILE)) {
            channels.stream().map(channel -> channel.replaceFirst(":.*", "")).distinct().forEach(this::sendDefaults);
        }
    }

    private String copyChannel(ByteBuf listed, ByteBuf accepted) {
        String id = ProtocolUtils.readString(listed);
        ProtocolUtils.writeString(accepted, id);
        if (keyed) {
            ProtocolUtils.writeString(accepted, id);
        }
        if (keyed || copyBoolean(listed, accepted)) {
            ProtocolUtils.writeString(accepted, ProtocolUtils.readString(listed)); // version
        }
        if (listed.readBoolean()) {
            ProtocolUtils.readVarInt(listed); // direction
        }
        listed.readBoolean(); // optional
        return id;
    }

    private static boolean copyBoolean(ByteBuf from, ByteBuf to) {
        boolean value = from.readBoolean();
        to.writeBoolean(value);
        return value;
    }

    private static int copyVarInt(ByteBuf from, ByteBuf to) {
        int value = ProtocolUtils.readVarInt(from);
        ProtocolUtils.writeVarInt(to, value);
        return value;
    }

    // An empty file means default values; without any file a mod that reads its settings stops the client.
    private void sendDefaults(String mod) {
        for (String suffix : SYNCED_SETTINGS) {
            ByteBuf file = Unpooled.buffer();
            ProtocolUtils.writeString(file, mod + suffix);
            ProtocolUtils.writeVarInt(file, 0);
            send(CONFIG_FILE, file);
        }
    }

    private void send(String channel, ByteBuf content) {
        player.getConnection().write(new PluginMessagePacket(channel, content));
    }

    private final class Client extends ChannelInboundHandlerAdapter {
        @Override
        public void channelRead(ChannelHandlerContext ctx, Object msg) {
            if (msg instanceof PluginMessagePacket packet && REGISTER.equals(packet.getChannel())) {
                try {
                    accept(packet.content());
                } finally {
                    packet.release();
                }
                end();
                return;
            }
            boolean nameless = player.getClientBrand() == null;
            ctx.fireChannelRead(msg);
            if (nameless && player.getClientBrand() != null) {
                greet();
            }
        }
    }
}
