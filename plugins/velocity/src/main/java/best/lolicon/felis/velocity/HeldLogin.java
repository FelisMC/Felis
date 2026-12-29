package best.lolicon.felis.velocity;

import com.electronwill.nightconfig.core.CommentedConfig;
import com.electronwill.nightconfig.core.io.ParsingException;
import com.electronwill.nightconfig.core.io.ParsingMode;
import com.electronwill.nightconfig.toml.TomlFormat;
import com.electronwill.nightconfig.toml.TomlParser;
import com.electronwill.nightconfig.toml.TomlWriter;
import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.ByteBufUtil;
import io.netty.buffer.Unpooled;
import io.netty.channel.Channel;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelOutboundHandlerAdapter;
import io.netty.channel.ChannelPromise;
import io.netty.channel.PendingWriteQueue;
import io.netty.util.AttributeKey;
import io.netty.util.ReferenceCountUtil;

import java.nio.ByteBuffer;
import java.nio.channels.ClosedChannelException;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Arrays;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;

/** Keeps a client in the login phase until its first server lets it in, because some mods negotiate with a server only there. */
final class HeldLogin {
    static final int REFUSAL = 0x00;
    static final int SUCCESS = 0x02;
    static final int QUERY = 0x04;
    static final int ANSWER = 0x02;
    static final int ACKNOWLEDGED = 0x03;

    private static final AttributeKey<HeldLogin> KEY = AttributeKey.valueOf("felis-held-login");
    private static final String HOLDER = "felis-login-holder";
    private static final int FIRST_ID = 0x0F000000; // no play packet that may arrive late starts with such a number
    private static final int MAX_OPEN = 4096;
    private static final int MEMORY_BYTES = 4 << 20;
    private static final int ENTRY_BYTES = 128;
    private static final byte[] NO_ANSWER = new byte[0]; // some of Forge's queries expect none
    // Both channel names come with their length in front.
    private static final byte[] FORGE_HANDSHAKE = "\20fml:loginwrapper\15fml:handshake".getBytes(StandardCharsets.US_ASCII);
    private static final int FORGE_SETTINGS = 4;
    private static final Set<UUID> WANTED = ConcurrentHashMap.newKeySet();

    // Everything runs on the client's event loop, which Velocity uses for its server connections too.
    private final Channel client;
    private final Map<Integer, Question> open = new HashMap<>();
    private final Map<ByteBuffer, byte[]> answers = new HashMap<>();
    private int memory = MEMORY_BYTES;
    private int nextId = FIRST_ID;
    private boolean released;

    private HeldLogin(Channel client) {
        this.client = client;
    }

    /** Call before Velocity completes the login. */
    static void hold(Player player) {
        ProtocolVersion version = player.getProtocolVersion();
        boolean acknowledges = version.noLessThan(ProtocolVersion.MINECRAFT_1_20_2);
        boolean needed = !acknowledges || WANTED.contains(player.getUniqueId()) || !BackendLogins.forgeMark(player).isEmpty();
        if (needed && version.noLessThan(ProtocolVersion.MINECRAFT_1_13)) {
            hold(((ConnectedPlayer) player).getConnection().getChannel(), acknowledges);
        }
    }

    /** Has the player held at every later login, for the queries of mods; false when the client is too old to know queries. */
    static boolean want(Player player) {
        if (player.getProtocolVersion().lessThan(ProtocolVersion.MINECRAFT_1_13)) {
            return false;
        }
        WANTED.add(player.getUniqueId());
        return true;
    }

    /** acknowledges: the client confirms the end of its login, and Velocity contacts no server before that. */
    static void hold(Channel client, boolean acknowledges) {
        HeldLogin login = new HeldLogin(client);
        Holder holder = login.new Holder(acknowledges);
        client.attr(KEY).set(login);
        client.pipeline().addBefore(Connections.MINECRAFT_ENCODER, HOLDER, holder);
        client.pipeline().addBefore(Connections.MINECRAFT_DECODER, null, login.new Answers(holder));
    }

    static HeldLogin of(Channel client) {
        return client.attr(KEY).get();
    }

    /** Passes a server's query to the client, or repeats what the client answered during its login; false when it can do neither. */
    boolean ask(byte[] query, Consumer<byte[]> reply) {
        ByteBuffer key = digest(query);
        if (released) {
            byte[] earlier = answers.get(key);
            if (earlier != null && earlier != NO_ANSWER) {
                reply.accept(earlier);
            }
            return earlier != null;
        }
        if (!client.isActive() || open.size() >= MAX_OPEN) {
            return false;
        }
        int id = nextId++;
        remember(key, NO_ANSWER);
        open.put(id, new Question(key, reply));
        ByteBuf packet = client.alloc().ioBuffer(query.length + 6);
        ProtocolUtils.writeVarInt(packet, QUERY);
        ProtocolUtils.writeVarInt(packet, id);
        packet.writeBytes(query);
        client.pipeline().context(HOLDER).writeAndFlush(packet);
        return true;
    }

    // A client that has used up its memory reconnects where it could have stayed.
    private void remember(ByteBuffer key, byte[] answer) {
        memory -= ENTRY_BYTES + answer.length;
        if (memory < 0) {
            answers.clear();
            return;
        }
        answers.put(key, answer);
    }

    private boolean answered(ByteBuf packet) {
        ByteBuf in = packet.slice();
        if (!in.isReadable() || ProtocolUtils.readVarInt(in) != ANSWER || !in.isReadable()) {
            return false;
        }
        Question question = open.remove(ProtocolUtils.readVarInt(in));
        if (question == null) {
            return false;
        }
        byte[] answer = ByteBufUtil.getBytes(in);
        remember(question.key(), answer);
        question.reply().accept(answer);
        return true;
    }

    private static boolean starts(Object msg, int id) {
        return msg instanceof ByteBuf packet && packet.isReadable() && packet.getByte(packet.readerIndex()) == id;
    }

    private static ByteBuffer digest(byte[] query) {
        try {
            return ByteBuffer.wrap(MessageDigest.getInstance("SHA-256").digest(sorted(query)));
        } catch (NoSuchAlgorithmException e) {
            throw new AssertionError(e);
        }
    }

    /** The query with a server's settings in alphabetical order, because Forge writes them in another one after the first start. */
    private static byte[] sorted(byte[] query) {
        if (Arrays.mismatch(query, FORGE_HANDSHAKE) != FORGE_HANDSHAKE.length) {
            return query;
        }
        ByteBuf in = Unpooled.wrappedBuffer(query).skipBytes(FORGE_HANDSHAKE.length);
        ProtocolUtils.readVarInt(in);
        if (in.readByte() != FORGE_SETTINGS) {
            return query;
        }
        String file = ProtocolUtils.readString(in);
        ProtocolUtils.readVarInt(in);
        CommentedConfig settings = TomlFormat.newConfig(TreeMap::new);
        try {
            new TomlParser().parse(in.toString(StandardCharsets.UTF_8), settings, ParsingMode.REPLACE);
        } catch (ParsingException e) {
            return query;
        }
        return (file + '\n' + new TomlWriter().writeToString(settings)).getBytes(StandardCharsets.UTF_8);
    }

    private record Question(ByteBuffer key, Consumer<byte[]> reply) {
    }

    private final class Holder extends ChannelOutboundHandlerAdapter {
        private final boolean acknowledges;
        private PendingWriteQueue held;

        Holder(boolean acknowledges) {
            this.acknowledges = acknowledges;
        }

        @Override
        public void handlerAdded(ChannelHandlerContext ctx) {
            held = new PendingWriteQueue(ctx);
        }

        @Override
        public void write(ChannelHandlerContext ctx, Object msg, ChannelPromise promise) {
            boolean success = held.isEmpty();
            if (success && !starts(msg, SUCCESS)) {
                ctx.write(msg, promise);
                return;
            }
            held.add(msg, promise);
            if (success && acknowledges) {
                ctx.executor().execute(this::acknowledgeEarly); // Velocity expects it only after this write
            }
            if (success || released) {
                return;
            }
            released = true;
            if (acknowledges) {
                held.removeAndWrite(); // the success; the client's own acknowledgement releases the rest
                return;
            }
            ctx.pipeline().remove(this);
        }

        private void acknowledgeEarly() {
            if (client.isActive()) {
                client.pipeline().context(Answers.class).fireChannelRead(client.alloc().buffer(1).writeByte(ACKNOWLEDGED));
            }
        }

        @Override
        public void handlerRemoved(ChannelHandlerContext ctx) {
            if (released && client.isActive()) {
                held.removeAndWriteAll();
                ctx.flush();
                return;
            }
            held.removeAndFailAll(new ClosedChannelException());
        }
    }

    private final class Answers extends ChannelInboundHandlerAdapter {
        private final Holder holder;

        Answers(Holder holder) {
            this.holder = holder;
        }

        @Override
        public void channelRead(ChannelHandlerContext ctx, Object msg) {
            if (!taken(ctx, msg)) {
                ctx.fireChannelRead(msg);
                return;
            }
            ReferenceCountUtil.release(msg);
        }

        private boolean taken(ChannelHandlerContext ctx, Object msg) {
            if (released && ctx.pipeline().context(holder) != null && starts(msg, ACKNOWLEDGED)) {
                ctx.pipeline().remove(holder);
                return true;
            }
            return !open.isEmpty() && msg instanceof ByteBuf packet && answered(packet);
        }
    }
}
