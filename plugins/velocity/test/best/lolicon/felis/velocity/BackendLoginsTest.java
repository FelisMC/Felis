package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.proxy.crypto.IdentifiedKey;
import com.velocitypowered.api.proxy.server.ServerInfo;
import com.velocitypowered.proxy.VelocityServer;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.backend.LoginSessionHandler;
import com.velocitypowered.proxy.connection.backend.VelocityServerConnection;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.HandshakePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginSuccessPacket;
import com.velocitypowered.proxy.server.VelocityRegisteredServer;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.Unpooled;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.embedded.EmbeddedChannel;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.net.InetSocketAddress;
import java.security.KeyPairGenerator;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;

// Runs against the Velocity build the proxy image ships, whose internals the plugin relies on.
public final class BackendLoginsTest {
    private static final IdentifiedKey PLAYER_KEY = Fakes.fake(IdentifiedKey.class, (m, a) -> Fakes.UNANSWERED);

    private static int checks;

    public static void main(String[] args) throws Exception {
        assertEq("the proxy keeps its connection manager", ConnectionManager.class, BackendLogins.connectionManager().getType());

        Login vanilla = new Login(ServerView.fromJson(Map.of("name", "vanilla", "software", Map.of("forwarding", "none"))));
        assertEq("vanilla: the key made for the online UUID is left out", null, vanilla.sentKey());
        vanilla.succeed();
        assertEq("vanilla: the login is admitted", true, vanilla.forwarded());
        assertEq("vanilla: a chat session is held back", false, vanilla.passes(chatSession()));
        assertEq("vanilla: other packets pass", true, vanilla.passes(Unpooled.wrappedBuffer(new byte[400])));

        Login byHand = new Login(ServerView.fromJson(Map.of("name", "by-hand", "software", Map.of("forwarding", "none"))));
        byHand.sentKey();
        byHand.askForProfile();
        byHand.succeed();
        assertEq("forwarding set up by hand: the chat session passes", true, byHand.passes(chatSession()));

        Login paper = new Login(ServerView.fromJson(Map.of("name", "paper", "software", Map.of("forwarding", "velocity"))));
        assertEq("paper: the key is sent", PLAYER_KEY, paper.sentKey());
        paper.succeed();
        assertEq("paper: a login without the signed profile stays refused", false, paper.forwarded());
        assertEq("paper: the chat session passes", true, paper.passes(chatSession()));

        Login unknown = new Login(null);
        unknown.sentKey();
        unknown.succeed();
        assertEq("a server Felis does not know stays refused", false, unknown.forwarded());

        System.out.println("BackendLoginsTest OK (" + checks + " checks)");
    }

    /** One connection to a backend, with Velocity's own login handler behind the handler under test. */
    private static final class Login {
        private final Field informationForwarded = BackendLogins.informationForwarded();
        private final LoginSessionHandler handler;
        private final EmbeddedChannel channel;

        Login(ServerView view) throws Exception {
            VelocityServerConnection backend = new VelocityServerConnection(new VelocityRegisteredServer(null,
                    new ServerInfo("backend", InetSocketAddress.createUnresolved("backend", 25565))), null, null, null);
            Constructor<LoginSessionHandler> created = LoginSessionHandler.class.getDeclaredConstructor(
                    VelocityServer.class, VelocityServerConnection.class, CompletableFuture.class);
            created.setAccessible(true);
            handler = created.newInstance(null, backend, new CompletableFuture<>());

            // Velocity's connection must be found in the pipeline without acting on what arrives.
            ChannelInboundHandlerAdapter end = new ChannelInboundHandlerAdapter() {
                @Override
                public void channelRead(ChannelHandlerContext ctx, Object msg) {
                }
            };
            channel = new EmbeddedChannel(new BackendLogins(name -> view, informationForwarded), end);
            MinecraftConnection connection = new MinecraftConnection(channel, null);
            connection.setAssociation(backend);
            channel.pipeline().addLast(connection);
            connection.setActiveSessionHandler(StateRegistry.LOGIN, handler);
        }

        IdentifiedKey sentKey() {
            channel.writeOutbound(new HandshakePacket(), new ServerLoginPacket("Steve", PLAYER_KEY));
            channel.readOutbound();
            return ((ServerLoginPacket) channel.readOutbound()).getPlayerKey();
        }

        void askForProfile() throws IllegalAccessException {
            informationForwarded.setBoolean(handler, true);
        }

        void succeed() {
            channel.writeInbound(new ServerLoginSuccessPacket());
        }

        boolean forwarded() throws IllegalAccessException {
            return informationForwarded.getBoolean(handler);
        }

        boolean passes(ByteBuf packet) {
            channel.writeOutbound(packet);
            return channel.readOutbound() == packet;
        }
    }

    private static ByteBuf chatSession() throws Exception {
        KeyPairGenerator rsa = KeyPairGenerator.getInstance("RSA");
        rsa.initialize(2048);
        byte[] key = rsa.generateKeyPair().getPublic().getEncoded();
        return Unpooled.buffer().writeByte(0x09).writeLong(1).writeLong(2).writeLong(3)
                .writeByte(key.length & 0x7f | 0x80).writeByte(key.length >> 7).writeBytes(key)
                .writeByte(0x80).writeByte(0x04).writeBytes(new byte[512]);
    }

    private static void assertEq(String what, Object want, Object got) {
        checks++;
        if (!Objects.equals(want, got)) {
            throw new AssertionError(what + ": want " + want + ", got " + got);
        }
    }
}
