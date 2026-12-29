package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.ByteBufUtil;
import io.netty.channel.Channel;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelOutboundHandlerAdapter;
import io.netty.channel.ChannelPromise;
import io.netty.util.AttributeKey;
import io.netty.util.ReferenceCountUtil;

import java.nio.ByteBuffer;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HashMap;
import java.util.Map;
import java.util.function.Consumer;

/** Keeps a client in the login phase until its first server lets it in, because mods before 1.20.2 negotiate with a server only there. */
final class HeldLogin {
    static final int SUCCESS = 0x02;
    static final int QUERY = 0x04;
    static final int ANSWER = 0x02;

    private static final AttributeKey<HeldLogin> KEY = AttributeKey.valueOf("felis-held-login");
    private static final String HOLDER = "felis-login-holder";
    private static final int FIRST_ID = 0x0F000000; // no play packet that may arrive late starts with such a number
    private static final int MAX_OPEN = 4096;
    private static final int MEMORY_BYTES = 4 << 20;
    private static final int ENTRY_BYTES = 128;
    private static final byte[] NO_ANSWER = new byte[0]; // some of Forge's queries expect none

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
        if (version.lessThan(ProtocolVersion.MINECRAFT_1_13) || version.noLessThan(ProtocolVersion.MINECRAFT_1_20_2)) {
            return;
        }
        hold(((ConnectedPlayer) player).getConnection().getChannel());
    }

    static HeldLogin hold(Channel client) {
        HeldLogin login = new HeldLogin(client);
        client.attr(KEY).set(login);
        client.pipeline().addBefore(Connections.MINECRAFT_ENCODER, HOLDER, login.new Holder());
        client.pipeline().addBefore(Connections.MINECRAFT_DECODER, null, login.new Answers());
        return login;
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

    private static ByteBuffer digest(byte[] query) {
        try {
            return ByteBuffer.wrap(MessageDigest.getInstance("SHA-256").digest(query));
        } catch (NoSuchAlgorithmException e) {
            throw new AssertionError(e);
        }
    }

    private record Question(ByteBuffer key, Consumer<byte[]> reply) {
    }

    private final class Holder extends ChannelOutboundHandlerAdapter {
        private ByteBuf success;
        private ChannelPromise written;

        @Override
        public void write(ChannelHandlerContext ctx, Object msg, ChannelPromise promise) {
            if (success == null) {
                if (msg instanceof ByteBuf packet && packet.isReadable() && packet.getByte(packet.readerIndex()) == SUCCESS) {
                    success = packet;
                    written = promise;
                    return;
                }
                ctx.write(msg, promise);
                return;
            }
            released = true;
            ctx.write(success, written);
            success = null;
            ctx.write(msg, promise);
            ctx.pipeline().remove(this);
        }

        @Override
        public void handlerRemoved(ChannelHandlerContext ctx) {
            ReferenceCountUtil.release(success);
        }
    }

    private final class Answers extends ChannelInboundHandlerAdapter {
        @Override
        public void channelRead(ChannelHandlerContext ctx, Object msg) {
            if (open.isEmpty() || !(msg instanceof ByteBuf packet) || !answered(packet)) {
                ctx.fireChannelRead(msg);
                return;
            }
            packet.release();
        }
    }
}
