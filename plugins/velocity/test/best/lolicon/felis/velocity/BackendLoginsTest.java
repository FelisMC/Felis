package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.network.HandshakeIntent;
import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.crypto.IdentifiedKey;
import com.velocitypowered.api.proxy.server.ServerInfo;
import com.velocitypowered.api.util.GameProfile;
import com.velocitypowered.proxy.VelocityServer;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.backend.LoginSessionHandler;
import com.velocitypowered.proxy.connection.backend.VelocityServerConnection;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.packet.DisconnectPacket;
import com.velocitypowered.proxy.protocol.packet.HandshakePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginSuccessPacket;
import com.velocitypowered.proxy.server.VelocityRegisteredServer;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.ByteBufUtil;
import io.netty.buffer.Unpooled;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelOutboundHandlerAdapter;
import io.netty.channel.embedded.EmbeddedChannel;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.net.InetSocketAddress;
import java.net.SocketAddress;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

// Runs against the Velocity build the proxy image ships, whose internals the plugin relies on.
public final class BackendLoginsTest {
    private static final IdentifiedKey PLAYER_KEY = Fakes.fake(IdentifiedKey.class, (m, a) -> Fakes.UNANSWERED);
    private static final byte[] SECRET = "test-secret".getBytes(StandardCharsets.UTF_8);
    private static final UUID STEVE = UUID.fromString("8667ba71-b85a-4004-af54-457a9734eed7");
    private static final String FORGE = "fml:loginwrapper";
    private static final ServerView VANILLA = server("none");
    private static final ServerView PAPER = server("velocity");

    private static int checks;

    public static void main(String[] args) throws Exception {
        assertEq("the proxy keeps its connection manager", ConnectionManager.class, BackendLogins.connectionManager().getType());
        identities();
        refusals();
        forgeNegotiation();
        forgeMarks();
        System.out.println("BackendLoginsTest OK (" + checks + " checks)");
    }

    private static void identities() throws Exception {
        Login vanilla = new Login(VANILLA, new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test"));
        assertEq("vanilla: the key made for the online UUID is left out", null, vanilla.sentKey());
        vanilla.succeed();
        assertEq("vanilla: the login is admitted", true, vanilla.admitted());
        assertEq("vanilla: a chat session is held back", false, vanilla.passes(chatSession()));
        assertEq("vanilla: other packets pass", true, vanilla.passes(Unpooled.wrappedBuffer(new byte[400])));

        Login byHand = new Login(VANILLA, new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test"));
        byHand.sentKey();
        byHand.ask(3, "velocity:player_info", (byte) 1);
        byHand.succeed();
        assertEq("forwarding set up by hand: the chat session passes", true, byHand.passes(chatSession()));

        for (ProtocolVersion version : List.of(ProtocolVersion.MINECRAFT_1_12_2, ProtocolVersion.MINECRAFT_1_20)) {
            Login paper = new Login(PAPER, new Client(version, "mc.test"));
            assertEq(version + ": the key is sent", PLAYER_KEY, paper.sentKey());
            paper.ask(7, "velocity:player_info", (byte) 1);
            ByteBuf profile = paper.answer(7);
            byte[] signature = ByteBufUtil.getBytes(profile.readBytes(32));
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(SECRET, "HmacSHA256"));
            assertEq(version + ": the profile is signed", true, Arrays.equals(mac.doFinal(ByteBufUtil.getBytes(profile)), signature));
            assertEq(version + ": forwarding version", 1, ProtocolUtils.readVarInt(profile));
            assertEq(version + ": the player's own address", "192.0.2.7", ProtocolUtils.readString(profile));
            assertEq(version + ": the online UUID", STEVE, ProtocolUtils.readUuid(profile));
            paper.succeed();
            assertEq(version + ": the login is admitted", true, paper.admitted());
            assertEq(version + ": the chat session passes", true, paper.passes(chatSession()));
        }
    }

    private static void refusals() throws Exception {
        for (ServerView view : Arrays.asList(PAPER, null)) {
            Login unasked = new Login(view, new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test"));
            unasked.sentKey();
            unasked.succeed();
            assertEq("a server that takes no signed profile although it should: refused", false, unasked.admitted());
            assertEq("refused with a reason", DisconnectPacket.class, unasked.received.getLast().getClass());
        }
    }

    private static void forgeNegotiation() throws Exception {
        Client client = new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test\0FML3\0");
        HeldLogin.hold(client.channel);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS, 1}));
        assertEq("the client is kept in the login phase", null, client.channel.readOutbound());

        Login first = new Login(PAPER, client);
        first.sentKey();
        first.ask(1, FORGE, (byte) 10);
        ByteBuf query = client.channel.readOutbound();
        assertEq("the query reaches the client", HeldLogin.QUERY, ProtocolUtils.readVarInt(query));
        int id = ProtocolUtils.readVarInt(query);
        assertEq("on Forge's channel", FORGE, ProtocolUtils.readString(query));
        assertEq("unchanged", (byte) 10, query.readByte());
        ByteBuf reply = Unpooled.buffer();
        ProtocolUtils.writeVarInt(reply, HeldLogin.ANSWER);
        ProtocolUtils.writeVarInt(reply, id);
        client.channel.writeInbound(reply.writeBoolean(true).writeByte(20));
        assertEq("the reply goes no further than the relay", null, client.channel.readInbound());
        assertEq("the server gets the client's answer", (byte) 20, first.answer(1).readByte());
        first.ask(2, FORGE, (byte) 11);
        client.channel.readOutbound();
        assertEq("a query without an answer leaves the server waiting", null, first.channel.readOutbound());

        ByteBuf join = Unpooled.wrappedBuffer(new byte[] {0x28});
        client.channel.writeOutbound(join);
        assertEq("then the login ends", (byte) HeldLogin.SUCCESS, client.channel.<ByteBuf>readOutbound().getByte(0));
        assertEq("before the next packet", join, client.channel.readOutbound());

        Login again = new Login(PAPER, client);
        again.sentKey();
        again.ask(5, FORGE, (byte) 10);
        assertEq("back on a server with the same mods: answered as before", (byte) 20, again.answer(5).readByte());
        again.ask(6, FORGE, (byte) 11);
        assertEq("a query that had no answer has none now", null, again.channel.readOutbound());
        assertEq("no need to reconnect", List.of(), again.reconnects);
        again.ask(7, FORGE, (byte) 12);
        assertEq("other mods: the player reconnects", List.of("backend"), again.reconnects);
        assertEq("the client is asked nothing outside its login", null, client.channel.readOutbound());

        Client vanilla = new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test");
        Login declined = new Login(PAPER, vanilla);
        declined.sentKey();
        declined.ask(1, FORGE, (byte) 10);
        assertEq("a client without Forge: Velocity declines the query", 1, declined.received.size());
        assertEq("and the player stays", List.of(), declined.reconnects);
    }

    private static void forgeMarks() throws Exception {
        Map<String, String> addresses = Map.of(
                "mc.test", "mc.test",
                "mc.test\0FML2\0", "mc.test\0FML2\0",
                "mc.test\0FML3\0", "mc.test\0FML3\0",
                "mc.test\0FML3\0" + "192.0.2.1\0" + STEVE, "mc.test\0FML3\0");
        for (Map.Entry<String, String> address : addresses.entrySet()) {
            Login login = new Login(VANILLA, new Client(ProtocolVersion.MINECRAFT_1_20, address.getKey()));
            assertEq("only Forge's mark is passed on", address.getValue(), login.sentAddress());
        }
    }

    private static ServerView server(String forwarding) {
        return ServerView.fromJson(Map.of("name", "backend", "software", Map.of("forwarding", forwarding)));
    }

    /** A player's own connection, whose packets are not encoded. */
    private static final class Client {
        private final EmbeddedChannel channel = new EmbeddedChannel() {
            @Override
            protected SocketAddress remoteAddress0() {
                return new InetSocketAddress("192.0.2.7", 40000);
            }
        };
        private final ConnectedPlayer player;

        Client(ProtocolVersion version, String address) throws Exception {
            addCodecs(channel);
            MinecraftConnection connection = connection(channel, version);
            Constructor<ConnectedPlayer> created = ConnectedPlayer.class.getDeclaredConstructor(VelocityServer.class,
                    GameProfile.class, MinecraftConnection.class, InetSocketAddress.class, String.class, boolean.class,
                    HandshakeIntent.class, IdentifiedKey.class);
            created.setAccessible(true);
            player = created.newInstance(null, new GameProfile(STEVE, "Steve", List.of()), connection,
                    InetSocketAddress.createUnresolved("mc.test", 25565), address, true, HandshakeIntent.LOGIN, null);
        }
    }

    /** One connection to a backend, with Velocity's own login handler behind the handler under test. */
    private static final class Login {
        private final Field informationForwarded = BackendLogins.informationForwarded();
        private final List<Object> received = new ArrayList<>();
        private final List<String> reconnects = new ArrayList<>();
        private final LoginSessionHandler handler;
        private final EmbeddedChannel channel = new EmbeddedChannel();

        Login(ServerView view, Client client) throws Exception {
            VelocityServerConnection backend = new VelocityServerConnection(new VelocityRegisteredServer(null,
                    new ServerInfo("backend", InetSocketAddress.createUnresolved("backend", 25565))), null, client.player, null);
            Constructor<LoginSessionHandler> created = LoginSessionHandler.class.getDeclaredConstructor(
                    VelocityServer.class, VelocityServerConnection.class, CompletableFuture.class);
            created.setAccessible(true);
            handler = created.newInstance(null, backend, new CompletableFuture<>());

            // Velocity's connection must be found in the pipeline without acting on what arrives.
            ChannelInboundHandlerAdapter end = new ChannelInboundHandlerAdapter() {
                @Override
                public void channelRead(ChannelHandlerContext ctx, Object msg) {
                    received.add(msg);
                }
            };
            addCodecs(channel);
            channel.pipeline().addLast(new BackendLogins(() -> SECRET, name -> view,
                    (player, server) -> reconnects.add(server), informationForwarded), end);
            MinecraftConnection connection = connection(channel, client.player.getProtocolVersion());
            connection.setAssociation(backend);
            channel.pipeline().addLast(connection);
            connection.setActiveSessionHandler(StateRegistry.LOGIN, handler);
        }

        String sentAddress() {
            HandshakePacket handshake = new HandshakePacket();
            handshake.setServerAddress("mc.test");
            channel.writeOutbound(handshake);
            return ((HandshakePacket) channel.readOutbound()).getServerAddress();
        }

        IdentifiedKey sentKey() {
            sentAddress();
            channel.writeOutbound(new ServerLoginPacket("Steve", PLAYER_KEY));
            return ((ServerLoginPacket) channel.readOutbound()).getPlayerKey();
        }

        void ask(int id, String about, byte data) {
            ByteBuf query = Unpooled.buffer();
            ProtocolUtils.writeVarInt(query, HeldLogin.QUERY);
            ProtocolUtils.writeVarInt(query, id);
            ProtocolUtils.writeString(query, about);
            channel.writeInbound(query.writeByte(data));
        }

        ByteBuf answer(int id) {
            ByteBuf answer = channel.readOutbound();
            assertEq("the server gets an answer", HeldLogin.ANSWER, ProtocolUtils.readVarInt(answer));
            assertEq("to its query", id, ProtocolUtils.readVarInt(answer));
            assertEq("which is not declined", true, answer.readBoolean());
            return answer;
        }

        void succeed() {
            channel.writeInbound(new ServerLoginSuccessPacket());
        }

        boolean admitted() throws IllegalAccessException {
            return informationForwarded.getBoolean(handler) && received.getLast() instanceof ServerLoginSuccessPacket;
        }

        boolean passes(ByteBuf packet) {
            channel.outboundMessages().clear();
            channel.writeOutbound(packet);
            return channel.readOutbound() == packet;
        }
    }

    // Velocity's own setter also expects its codecs in the pipeline.
    private static MinecraftConnection connection(EmbeddedChannel channel, ProtocolVersion version) throws Exception {
        MinecraftConnection connection = new MinecraftConnection(channel, null);
        Field field = MinecraftConnection.class.getDeclaredField("protocolVersion");
        field.setAccessible(true);
        field.set(connection, version);
        return connection;
    }

    private static void addCodecs(EmbeddedChannel channel) {
        channel.pipeline().addLast(Connections.MINECRAFT_DECODER, new ChannelInboundHandlerAdapter());
        channel.pipeline().addLast(Connections.MINECRAFT_ENCODER, new ChannelOutboundHandlerAdapter());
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
