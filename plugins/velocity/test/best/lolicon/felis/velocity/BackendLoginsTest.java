package best.lolicon.felis.velocity;

import best.lolicon.felis.link.ModTags;
import best.lolicon.felis.link.ServerView;

import com.velocitypowered.api.network.HandshakeIntent;
import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.crypto.IdentifiedKey;
import com.velocitypowered.api.proxy.server.ServerInfo;
import com.velocitypowered.api.util.GameProfile;
import com.velocitypowered.natives.util.Natives;
import com.velocitypowered.proxy.VelocityServer;
import com.velocitypowered.proxy.connection.MinecraftConnection;
import com.velocitypowered.proxy.connection.backend.LoginSessionHandler;
import com.velocitypowered.proxy.connection.backend.VelocityServerConnection;
import com.velocitypowered.proxy.connection.client.ConnectedPlayer;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.StateRegistry;
import com.velocitypowered.proxy.protocol.netty.MinecraftCompressDecoder;
import com.velocitypowered.proxy.protocol.netty.MinecraftCompressorAndLengthEncoder;
import com.velocitypowered.proxy.protocol.netty.MinecraftDecoder;
import com.velocitypowered.proxy.protocol.netty.MinecraftVarintLengthEncoder;
import com.velocitypowered.proxy.protocol.packet.AvailableCommandsPacket;
import com.velocitypowered.proxy.protocol.packet.DisconnectPacket;
import com.velocitypowered.proxy.protocol.packet.HandshakePacket;
import com.velocitypowered.proxy.protocol.packet.PluginMessagePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginSuccessPacket;
import com.velocitypowered.proxy.protocol.packet.config.TagsUpdatePacket;
import com.velocitypowered.proxy.server.VelocityRegisteredServer;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.ByteBufUtil;
import io.netty.buffer.Unpooled;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInboundHandlerAdapter;
import io.netty.channel.ChannelOutboundHandlerAdapter;
import io.netty.channel.ChannelPromise;
import io.netty.channel.embedded.EmbeddedChannel;
import net.kyori.adventure.nbt.CompoundBinaryTag;

import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.net.InetSocketAddress;
import java.net.SocketAddress;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

// Runs against the Velocity build the proxy image ships, whose internals the plugin relies on.
public final class BackendLoginsTest {
    private static final IdentifiedKey PLAYER_KEY = Fakes.fake(IdentifiedKey.class, (m, a) -> Fakes.UNANSWERED);
    private static final byte[] SECRET = "test-secret".getBytes(StandardCharsets.UTF_8);
    private static final UUID STEVE = UUID.fromString("8667ba71-b85a-4004-af54-457a9734eed7");
    private static final UUID OTHER_SERVICE = UUID.nameUUIDFromBytes("skin-site:steve".getBytes(StandardCharsets.UTF_8));
    private static final String FORGE = "fml:loginwrapper";
    private static final String SPACE = "login";
    private static final String LOBBY = "lobby";
    private static final ModTags MOD_TAGS = new ModTags("1", Map.of(
            "tags/item", List.of("minecraft:swords", "tools:mallets"), "trim_material", List.of("minecraft:iron", "tools:slate")));
    private static final ServerView VANILLA = server("none");
    private static final ServerView PAPER = server("velocity");

    private static int checks;

    public static void main(String[] args) throws Exception {
        assertEq("the proxy keeps its connection manager", ConnectionManager.class, BackendLogins.connectionManager().getType());
        identities();
        refusals();
        forgeNegotiation();
        forgeSettings();
        acknowledgedLogin();
        lateCompression();
        configurationPings();
        spaceTags();
        spaceEntries();
        forgeMarks();
        neoForgeGreeting();
        ungreeted();
        commandTrees();
        unansweredQueries();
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

        for (ServerView view : List.of(VANILLA, PAPER)) {
            Login thirdParty = new Login(view, new Client(ProtocolVersion.MINECRAFT_1_20, "mc.test", OTHER_SERVICE));
            thirdParty.sentKey();
            thirdParty.ask(9, "velocity:player_info", (byte) 1);
            thirdParty.succeed();
            assertEq("an account of another service: the login is admitted", true, thirdParty.admitted());
            assertEq("the chat session Mojang signed nothing in is held back", false, thirdParty.passes(chatSession()));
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
        HeldLogin.hold(client.channel, false);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS, 1}));
        assertEq("the client is kept in the login phase", null, client.channel.readOutbound());

        Login first = new Login(PAPER, client);
        first.sentKey();
        first.ask(1, FORGE, (byte) 10);
        client.reply((byte) 10, (byte) 20);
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

    private static void forgeSettings() throws Exception {
        Client client = new Client(ProtocolVersion.MINECRAFT_1_16_4, "mc.test\0FML2\0");
        HeldLogin.hold(client.channel, false);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS, 1}));
        Login first = new Login(PAPER, client);
        first.sentKey();
        first.ask(1, FORGE, settings("\n[server]\n\t#Range: 1 ~ 9\n\tlimit = 3\n\tnames = [\"b\", \"a\"]\n\n[world]\n\tlimit = 5\n"));
        client.reply((byte) "fml:handshake".length(), (byte) 20);
        first.answer(1);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {0x28}));

        Login again = new Login(PAPER, client);
        again.sentKey();
        again.ask(5, FORGE, settings("\n[world]\n\tlimit = 5\n\n[server]\n\tnames = [\"b\", \"a\"]\n\t#Range: 1 ~ 9\n\tlimit = 3\n"));
        assertEq("the same settings in another order: answered as before", (byte) 20, again.answer(5).readByte());
        assertEq("the player stays", List.of(), again.reconnects);
        again.ask(6, FORGE, settings("\n[server]\n\t#Range: 1 ~ 9\n\tlimit = 5\n\tnames = [\"b\", \"a\"]\n\n[world]\n\tlimit = 3\n"));
        assertEq("other settings: the player reconnects", List.of("backend"), again.reconnects);
        again.ask(7, FORGE, settings("\n[server\n"));
        assertEq("unreadable settings count as other ones", 2, again.reconnects.size());
    }

    private static byte[] settings(String toml) {
        return handshake(text(text(Unpooled.buffer().writeByte(4), "forge-server.toml"), toml));
    }

    private static byte[] handshake(ByteBuf message) {
        ByteBuf wrapped = text(Unpooled.buffer(), "fml:handshake");
        ProtocolUtils.writeVarInt(wrapped, message.readableBytes());
        return ByteBufUtil.getBytes(wrapped.writeBytes(message));
    }

    // NeoForge 1.20.2, whose client confirms the end of its login.
    private static void acknowledgedLogin() throws Exception {
        Client client = new Client(ProtocolVersion.MINECRAFT_1_20_2, "mc.test\0FML3");
        HeldLogin.hold(client.channel, true);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS, 1}));
        assertEq("the client is kept in the login phase", null, client.channel.readOutbound());
        ByteBuf early = client.channel.readInbound();
        assertEq("while Velocity goes on to the server", (byte) HeldLogin.ACKNOWLEDGED, early.readByte());
        assertEq("with a whole packet", false, early.isReadable());

        Login login = new Login(PAPER, client);
        login.sentKey();
        login.ask(3, FORGE, numbered(3, settings("\nlimit = 3\nname = \"a\"\n")));
        assertEq("the query reaches the client", HeldLogin.QUERY, ProtocolUtils.readVarInt(client.channel.readOutbound()));
        client.answer(3, (byte) 20);
        assertEq("the answer goes no further than the relay", null, client.channel.readInbound());
        assertEq("the server gets it", (byte) 20, login.answer(3).readByte());
        login.ask(1, FORGE, numbered(1, mods("waystones", "minecraft:block", "minecraft:item")));
        client.channel.readOutbound();
        client.answer(1, (byte) 21);
        login.answer(1);
        login.ask(5,FORGE, numbered(5, new byte[] {5}));
        client.channel.readOutbound();

        ByteBuf brand = Unpooled.wrappedBuffer(new byte[] {0x00, 1});
        ByteBuf registries = Unpooled.wrappedBuffer(new byte[] {0x05, 1});
        client.channel.writeOutbound(brand, registries);
        assertEq("then the login ends", (byte) HeldLogin.SUCCESS, client.channel.<ByteBuf>readOutbound().getByte(0));
        assertEq("the client confirms before it gets more", null, client.channel.readOutbound());
        client.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.ACKNOWLEDGED}));
        assertEq("Velocity gets one confirmation", null, client.channel.readInbound());
        assertEq("the server's first packet", brand, client.channel.readOutbound());
        assertEq("and its second", registries, client.channel.readOutbound());
        client.channel.writeOutbound(registries);
        assertEq("and all later ones", registries, client.channel.readOutbound());
        client.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.ACKNOWLEDGED, 1}));
        assertEq("later packets of the client pass", true, client.channel.readInbound() != null);
        client.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.ANSWER, 5}));
        assertEq("also one that looks like an answer still missing", true, client.channel.readInbound() != null);

        Login again = new Login(PAPER, client);
        again.sentKey();
        again.ask(3, FORGE, numbered(3, settings("\nname = \"a\"\nlimit = 3\n")));
        assertEq("the same settings in another order: answered as before", (byte) 20, again.answer(3).readByte());
        again.ask(1, FORGE, numbered(1, mods("waystones", "minecraft:item", "minecraft:block")));
        assertEq("the same mods with the registries in another order", (byte) 21, again.answer(1).readByte());
        assertEq("the player stays", List.of(), again.reconnects);
        again.ask(1, FORGE, numbered(1, mods("botania", "minecraft:item", "minecraft:block")));
        assertEq("other mods: the player reconnects", List.of("backend"), again.reconnects);
    }

    private static byte[] mods(String mod, String... registries) {
        ByteBuf message = text(Unpooled.buffer().writeByte(1).writeByte(1), mod);
        text(text(message.writeByte(1), mod + ":network"), "1.0").writeByte(registries.length);
        for (String registry : registries) {
            text(message, registry);
        }
        return handshake(message.writeByte(0));
    }

    // NeoForge of 1.20.2 only; its client takes the number of its answer from inside the query.
    private static byte[] numbered(int number, byte[] handshake) {
        return ByteBufUtil.getBytes(text(Unpooled.buffer().writeByte(number), FORGE).writeBytes(handshake));
    }

    // From 26.4 on, both sides compress what follows the client's acknowledgement, and nothing before.
    private static void lateCompression() throws Exception {
        Client client = new Client(ProtocolVersion.MINECRAFT_26_4, "mc.test");
        client.channel.pipeline().addBefore(Connections.MINECRAFT_DECODER, Connections.FRAME_ENCODER, MinecraftVarintLengthEncoder.INSTANCE);
        client.channel.pipeline().addBefore(Connections.HANDLER, null, new ChannelInboundHandlerAdapter() {
            @Override
            public void channelRead(ChannelHandlerContext ctx, Object msg) {
                ctx.pipeline().remove(Connections.FRAME_ENCODER); // these two are Velocity's reaction to the acknowledgement
                ctx.pipeline().addBefore(Connections.MINECRAFT_ENCODER, Connections.COMPRESSION_ENCODER,
                        new MinecraftCompressorAndLengthEncoder(256, Natives.compress.get().create(-1)));
            }
        });
        HeldLogin.hold(client.channel, true);
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS, 1}));

        Login login = new Login(PAPER, client);
        login.sentKey();
        login.ask(7, "mod:hi", (byte) 1);
        assertEq("the query has a length in front", "0a0407066d6f643a686901", client.sent());
        client.answer(7, (byte) 20);
        assertEq("the server gets the answer", (byte) 20, login.answer(7).readByte());
        client.channel.writeOutbound(Unpooled.wrappedBuffer(new byte[] {0x05, 1}));
        assertEq("so has the end of the login", "020201", client.sent());
        client.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.ACKNOWLEDGED}));
        assertEq("the rest is in the compressed form", "03000501", client.sent());
    }

    // Paper of 1.21.11 sends a keep-alive every second, and disconnects over an answer that skips one.
    private static void configurationPings() throws Exception {
        String keepAlive = "040000000000044bac";
        Login recent = translated(ProtocolVersion.MINECRAFT_1_16_4, ProtocolVersion.MINECRAFT_1_21_11);
        assertEq("a client without a configuration phase: the proxy answers", keepAlive, recent.exchange(keepAlive));
        assertEq("and the client is not asked", true, recent.received.getLast() instanceof ServerLoginSuccessPacket);
        assertEq("the end of the phase reaches Via", null, recent.exchange("03"));
        assertEq("and is not lost", "03", ByteBufUtil.hexDump((ByteBuf) recent.received.getLast()));
        assertEq("the client answers what follows", null, recent.exchange(keepAlive));

        assertEq("a server without that phase: its packets are its own", null,
                translated(ProtocolVersion.MINECRAFT_1_16_4, ProtocolVersion.MINECRAFT_1_8).exchange(keepAlive));
        assertEq("a client with that phase answers itself", null,
                translated(ProtocolVersion.MINECRAFT_1_20_2, ProtocolVersion.MINECRAFT_1_21_11).exchange(keepAlive));
    }

    // Clients of 1.16 to 1.18.1 compare every list that arrives with the tags of their mods; those of 26.1 and later look each one up.
    private static void spaceTags() throws Exception {
        String stock = tagsPacket(Map.of("minecraft:swords", new int[] {5}));
        String completed = tagsPacket(new TreeMap<>(Map.of("minecraft:swords", new int[] {5}, "tools:mallets", new int[0])));

        Login old = translated(SPACE, ProtocolVersion.MINECRAFT_1_18, ProtocolVersion.MINECRAFT_26_3);
        old.exchange(stock);
        assertEq("the login space sends a client that compares no list", true, old.received.getLast() instanceof ServerLoginSuccessPacket);
        old.exchange("03");
        assertEq("the end of the phase arrives", "03", old.last());
        assertEq("the lobby's list has the mods' tags", completed,
                translated(LOBBY, ProtocolVersion.MINECRAFT_1_16, ProtocolVersion.MINECRAFT_26_3).receives(stock));
        assertEq("and so has the login space's", completed,
                translated(SPACE, ProtocolVersion.MINECRAFT_26_4_1, ProtocolVersion.MINECRAFT_26_3).receives(stock));

        assertEq("a client that needs none gets the list as it is", stock,
                translated(SPACE, ProtocolVersion.MINECRAFT_1_18_2, ProtocolVersion.MINECRAFT_26_3).receives(stock));
        assertEq("another server's list is its own", stock,
                translated("backend", ProtocolVersion.MINECRAFT_26_4_1, ProtocolVersion.MINECRAFT_26_3).receives(stock));
    }

    private static String tagsPacket(Map<String, int[]> items) {
        ByteBuf packet = Unpooled.buffer().writeByte(0x0e); // of 26.3
        new TagsUpdatePacket(Map.of("minecraft:item", items))
                .encode(packet, ProtocolUtils.Direction.CLIENTBOUND, ProtocolVersion.MINECRAFT_26_3);
        return ByteBufUtil.hexDump(packet);
    }

    // From 26.1 on, an item of a mod can need a registry entry of that mod, such as the material of an armor trim.
    private static void spaceEntries() throws Exception {
        String question = "0f00";
        String stock = materialsPacket(true, "minecraft:iron");
        Login space = translated(SPACE, ProtocolVersion.MINECRAFT_26_4_1, ProtocolVersion.MINECRAFT_26_3);
        assertEq("the server has no data pack in common with the client", "0700", space.exchange(question));
        assertEq("which is not asked", true, space.received.getLast() instanceof ServerLoginSuccessPacket);
        assertEq("the mods' entries get the content of another one", materialsPacket(true, "minecraft:iron", "tools:slate"), space.receives(stock));
        String bare = materialsPacket(false, "minecraft:iron");
        assertEq("where none has content, nothing is added", bare, space.receives(bare));
        assertEq("the end of the phase arrives", "03", space.receives("03"));

        Login backend = translated("backend", ProtocolVersion.MINECRAFT_26_4_1, ProtocolVersion.MINECRAFT_26_3);
        assertEq("another server asks the client itself", question, backend.receives(question));
        assertEq("and its registry is its own", stock, backend.receives(stock));
        assertEq("an older client gets the registry as it is", stock,
                translated(LOBBY, ProtocolVersion.MINECRAFT_1_21_11, ProtocolVersion.MINECRAFT_26_3).receives(stock));
    }

    private static String materialsPacket(boolean content, String... names) {
        ByteBuf packet = text(Unpooled.buffer().writeByte(0x07), "minecraft:trim_material"); // of 26.3 and 26.4
        ProtocolUtils.writeVarInt(packet, names.length);
        for (String name : names) {
            text(packet, name).writeBoolean(content);
            if (content) {
                ProtocolUtils.writeBinaryTag(packet, ProtocolVersion.MINECRAFT_26_3, CompoundBinaryTag.builder().putString("asset_name", "iron").build());
            }
        }
        return ByteBufUtil.hexDump(packet);
    }

    private static Login translated(ProtocolVersion client, ProtocolVersion server) throws Exception {
        return translated("backend", client, server);
    }

    private static Login translated(String name, ProtocolVersion client, ProtocolVersion server) throws Exception {
        Client player = new Client(client, "mc.test");
        player.brand("vanilla");
        Login login = new Login(PAPER, name, player);
        login.spoken = server;
        login.channel.pipeline().addFirst("via-encoder", new ChannelOutboundHandlerAdapter());
        login.channel.pipeline().addFirst("via-decoder", new ChannelInboundHandlerAdapter());
        login.sentKey();
        login.ask(1, "velocity:player_info", (byte) 1);
        login.answer(1);
        login.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.SUCCESS}));
        login.succeed();
        login.channel.pipeline().addBefore("via-encoder", Connections.COMPRESSION_ENCODER,
                new MinecraftCompressorAndLengthEncoder(256, Natives.compress.get().create(-1)));
        login.channel.pipeline().replace("via-encoder", "via-encoder", new ChannelOutboundHandlerAdapter() {
            @Override
            public void write(ChannelHandlerContext ctx, Object packet, ChannelPromise promise) {
                promise.setFailure(new IllegalStateException("not a packet of the client's version: " + packet));
            }
        });
        return login;
    }

    // The messages follow NeoForge's sources: ModdedNetworkQueryPayload and ModdedNetworkPayload of 1.20.4 and of 1.21.1.
    private static void neoForgeGreeting() throws Exception {
        Client old = new Client(ProtocolVersion.MINECRAFT_1_20_3, "mc.test");
        old.brand("neoforge");
        Login first = space(old);
        first.channel.writeInbound("features");
        assertEq("1.20.4: the client is asked before the server's first packet", "register 0000", old.message());
        assertEq("which waits", false, first.received.contains("features"));
        ByteBuf channels = Unpooled.buffer().writeByte(1);
        text(channels, "neoforge:config_file").writeBoolean(false).writeBoolean(true).writeByte(1).writeBoolean(false);
        text(channels.writeByte(1), "waystones:sync").writeBoolean(true);
        text(channels, "7").writeBoolean(false).writeBoolean(true);
        old.channel.writeInbound(new PluginMessagePacket("neoforge:register", channels));
        ByteBuf all = Unpooled.buffer().writeByte(1);
        text(all, "neoforge:config_file").writeBoolean(false);
        text(text(all.writeByte(1), "waystones:sync").writeBoolean(true), "7");
        assertEq("1.20.4: every channel is accepted", "network " + ByteBufUtil.hexDump(all), old.message());
        assertEq("1.20.4: the client needs no settings", null, old.channel.readOutbound());
        assertEq("the answer goes no further", null, old.channel.readInbound());
        assertEq("then the server's packet arrives", "features", first.received.getLast());

        Client recent = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test");
        Login second = space(recent);
        second.channel.writeInbound("brand", "features");
        assertEq("a client that has not said what it is: not asked yet", null, recent.channel.readOutbound());
        recent.brand("neoforge");
        assertEq("1.21.1: the client is asked", "register 00", recent.message());
        ByteBuf listed = Unpooled.buffer().writeByte(2);
        text(text(listed.writeByte(4).writeByte(1), "neoforge:config_file"), "1").writeBoolean(false).writeBoolean(false);
        text(text(listed.writeByte(1).writeByte(1), "waystones:sync"), "7").writeBoolean(true).writeByte(0).writeBoolean(false);
        ByteBuf accepted = Unpooled.buffer().writeByte(2);
        text(text(text(accepted.writeByte(4).writeByte(1), "neoforge:config_file"), "neoforge:config_file"), "1");
        text(text(text(accepted.writeByte(1).writeByte(1), "waystones:sync"), "waystones:sync"), "7");
        recent.channel.writeInbound(new PluginMessagePacket("neoforge:register", listed));
        assertEq("1.21.1: every channel is accepted", "network " + ByteBufUtil.hexDump(accepted), recent.message());
        for (String file : List.of("neoforge-server.toml", "neoforge-synced.toml", "waystones-server.toml", "waystones-synced.toml")) {
            assertEq("1.21.1: default settings", "config_file " + ByteBufUtil.hexDump(text(Unpooled.buffer(), file).writeByte(0)),
                    recent.message());
        }
        assertEq("the server's packets arrive in order", List.of("brand", "features"), second.received.subList(1, 3));

        Client thirdParty = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test", OTHER_SERVICE);
        thirdParty.brand("neoforge");
        space(thirdParty);
        assertEq("an account of another service: asked nothing by the login alone", null, thirdParty.channel.readOutbound());
    }

    private static void ungreeted() throws Exception {
        Client vanilla = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test");
        vanilla.brand("vanilla");
        Login space = space(vanilla);
        space.channel.writeInbound("features");
        assertEq("a client without NeoForge: nothing waits", "features", space.received.getLast());
        assertEq("and it is asked nothing", null, vanilla.channel.readOutbound());

        Client silent = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test");
        silent.brand("neoforge");
        Login waiting = space(silent);
        waiting.channel.writeInbound("features");
        assertEq("a client that does not answer: the server waits", false, waiting.received.contains("features"));
        waiting.channel.advanceTimeBy(3, TimeUnit.SECONDS);
        waiting.channel.runScheduledPendingTasks();
        assertEq("for a while", "features", waiting.received.getLast());

        Client modded = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test");
        modded.brand("neoforge");
        Login server = new Login(PAPER, modded);
        server.sentKey();
        server.ask(1, "velocity:player_info", (byte) 1);
        server.succeed();
        server.channel.writeInbound("features");
        assertEq("a player's server negotiates by itself", "features", server.received.getLast());
        assertEq("without a word from the proxy", null, modded.channel.readOutbound());
    }

    // Origins, for example, refuses a client that does not tell its version during the login.
    private static void unansweredQueries() throws Exception {
        Client modded = new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test");
        HeldLogin.hold(modded.player);
        assertEq("a recent client is not held", null, HeldLogin.of(modded.channel));
        Login first = refused(modded, "origins:handshake");
        assertEq("refused for want of an answer: the player reconnects", List.of("backend"), first.reconnects);
        assertEq("without the server's reason", 1, first.received.size());
        HeldLogin.hold(modded.player);
        assertEq("the next login is held, so that the client can answer", true, HeldLogin.of(modded.channel) != null);

        Login library = refused(new Client(ProtocolVersion.MINECRAFT_1_21, "mc.test"), "fabric-networking-api-v1:early_registration");
        assertEq("refused although no mod asked: the player learns the reason", 2, library.received.size());
        Login old = refused(new Client(ProtocolVersion.MINECRAFT_1_12_2, "mc.test"), "origins:handshake");
        assertEq("a client that never answers queries learns it too", 2, old.received.size());
        assertEq("and is not sent away for nothing", List.of(), old.reconnects);
    }

    private static Login refused(Client client, String query) throws Exception {
        Login login = new Login(PAPER, client);
        login.sentKey();
        login.ask(1, query, (byte) 1);
        login.channel.writeInbound(Unpooled.wrappedBuffer(new byte[] {HeldLogin.REFUSAL, 0}));
        return login;
    }

    // Forge of 1.13 and 1.14 leaves the name of its argument types empty; later versions number the types.
    private static void commandTrees() throws Exception {
        commandTree(ProtocolVersion.MINECRAFT_1_14_4, 0x11, text(Unpooled.buffer(), "minecraft:"), text(Unpooled.buffer(), "minecraft:nbt"));
        commandTree(ProtocolVersion.MINECRAFT_1_20, 0x10, Unpooled.buffer().writeByte(100), Unpooled.buffer().writeByte(8));
        compressedCommandTree();
    }

    private static void commandTree(ProtocolVersion version, int id, ByteBuf foreignType, ByteBuf ownType) throws Exception {
        Login login = new Login(VANILLA, new Client(version, "mc.test"));
        login.sentKey();
        login.play();
        ByteBuf foreign = tree(id, foreignType);
        login.channel.writeInbound(foreign);
        assertEq(version + ": a command tree that Velocity cannot read passes", foreign, login.received.getLast());
        login.channel.writeInbound(tree(id, ownType));
        assertEq(version + ": Velocity reads any other", AvailableCommandsPacket.class, login.received.getLast().getClass());
    }

    private static void compressedCommandTree() throws Exception {
        ProtocolVersion version = ProtocolVersion.MINECRAFT_26_4;
        Login login = new Login(VANILLA, new Client(version, "mc.test"));
        login.channel.pipeline().addBefore(Connections.HANDLER, null, new ChannelInboundHandlerAdapter() {
            @Override
            public void channelRead(ChannelHandlerContext ctx, Object msg) {
                if (msg instanceof ServerLoginSuccessPacket) { // what Velocity does on it since 26.4
                    ctx.pipeline().addBefore(Connections.MINECRAFT_DECODER, Connections.COMPRESSION_DECODER, new MinecraftCompressDecoder(
                            256, Natives.compress.get().create(-1), ProtocolUtils.Direction.CLIENTBOUND));
                }
                ctx.fireChannelRead(msg);
            }
        });
        login.sentKey();
        login.play();
        int id = StateRegistry.PLAY.getProtocolRegistry(ProtocolUtils.Direction.CLIENTBOUND, version).getPacketId(new AvailableCommandsPacket());
        String foreign = ByteBufUtil.hexDump(tree(id, Unpooled.buffer().writeByte(100)));
        assertEq("compression that starts after the login leaves such a tree recognizable", foreign, login.receives("00" + foreign));
    }

    /** A root whose only command takes one argument. */
    private static ByteBuf tree(int id, ByteBuf type) {
        ByteBuf tree = Unpooled.buffer().writeByte(id).writeByte(3);
        tree.writeByte(0).writeByte(1).writeByte(1);
        text(tree.writeByte(1).writeByte(1).writeByte(2), "config");
        text(tree.writeByte(2).writeByte(0), "mod").writeBytes(type);
        return tree.writeByte(0);
    }

    private static Login space(Client client) throws Exception {
        Login login = new Login(null, SPACE, client);
        login.sentKey();
        login.ask(1, "velocity:player_info", (byte) 1);
        login.succeed();
        assertEq("the login space admits the player", true, login.admitted());
        return login;
    }

    private static ByteBuf text(ByteBuf to, String text) {
        ProtocolUtils.writeString(to, text);
        return to;
    }

    private static void forgeMarks() throws Exception {
        Map<String, String> addresses = Map.of(
                "mc.test", "mc.test",
                "mc.test\0FML2\0", "mc.test\0FML2\0",
                "mc.test\0FML3\0", "mc.test\0FML3\0",
                "mc.test\0FML3", "mc.test\0FML3",
                "mc.test\0FML3\0" + "192.0.2.1\0" + STEVE, "mc.test\0FML3\0");
        for (Map.Entry<String, String> address : addresses.entrySet()) {
            Login login = new Login(VANILLA, new Client(ProtocolVersion.MINECRAFT_1_20, address.getKey()));
            assertEq("only Forge's mark is passed on", address.getValue(), login.sentAddress());
        }
        Client client = new Client(ProtocolVersion.MINECRAFT_26_3, "mc.test?_o=mc.test%3A25565&FORGE=0");
        assertEq("Forge of 26.4 is marked its own way", "mc.test?FORGE=0", new Login(VANILLA, client).sentAddress("mc.test\0FORGE"));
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
            this(version, address, STEVE);
        }

        Client(ProtocolVersion version, String address, UUID uuid) throws Exception {
            Method setClientBrand = ConnectedPlayer.class.getDeclaredMethod("setClientBrand", String.class);
            setClientBrand.setAccessible(true);
            addCodecs(channel);
            channel.pipeline().addLast(Connections.HANDLER, new ChannelInboundHandlerAdapter() {
                @Override
                public void channelRead(ChannelHandlerContext ctx, Object msg) throws Exception {
                    if (msg instanceof PluginMessagePacket brand && brand.getChannel().equals("minecraft:brand")) {
                        setClientBrand.invoke(player, ProtocolUtils.readString(brand.content()));
                        return;
                    }
                    ctx.fireChannelRead(msg);
                }
            });
            MinecraftConnection connection = connection(channel, version);
            Constructor<ConnectedPlayer> created = ConnectedPlayer.class.getDeclaredConstructor(VelocityServer.class,
                    GameProfile.class, MinecraftConnection.class, InetSocketAddress.class, String.class, boolean.class,
                    HandshakeIntent.class, IdentifiedKey.class);
            created.setAccessible(true);
            player = created.newInstance(null, new GameProfile(uuid, "Steve", List.of()), connection,
                    InetSocketAddress.createUnresolved("mc.test", 25565), address, true, HandshakeIntent.LOGIN, null);
        }

        void brand(String brand) {
            channel.writeInbound(new PluginMessagePacket("minecraft:brand", text(Unpooled.buffer(), brand)));
        }

        /** Takes the login query passed on to the client, and answers it. */
        void reply(byte asked, byte answer) {
            ByteBuf query = channel.readOutbound();
            assertEq("the query reaches the client", HeldLogin.QUERY, ProtocolUtils.readVarInt(query));
            int id = ProtocolUtils.readVarInt(query);
            assertEq("on Forge's channel", FORGE, ProtocolUtils.readString(query));
            assertEq("unchanged", asked, query.readByte());
            answer(id, answer);
        }

        void answer(int id, byte answer) {
            ByteBuf reply = Unpooled.buffer();
            ProtocolUtils.writeVarInt(reply, HeldLogin.ANSWER);
            ProtocolUtils.writeVarInt(reply, id);
            channel.writeInbound(reply.writeBoolean(true).writeByte(answer));
        }

        /** All bytes that went to the client since the last call. */
        String sent() {
            StringBuilder hex = new StringBuilder();
            for (ByteBuf part = channel.readOutbound(); part != null; part = channel.readOutbound()) {
                hex.append(ByteBufUtil.hexDump(part));
            }
            return hex.toString();
        }

        /** The next message to NeoForge's network in the client. */
        String message() {
            PluginMessagePacket packet = channel.readOutbound();
            return packet.getChannel().replaceFirst("^neoforge:", "") + " " + ByteBufUtil.hexDump(packet.content());
        }
    }

    /** One connection to a backend, with Velocity's own login handler behind the handler under test. */
    private static final class Login {
        private final Field informationForwarded = BackendLogins.informationForwarded();
        private final List<Object> received = new ArrayList<>();
        private final List<String> reconnects = new ArrayList<>();
        private final LoginSessionHandler handler;
        private final EmbeddedChannel channel = new EmbeddedChannel();
        private ProtocolVersion spoken = ProtocolVersion.UNKNOWN;

        Login(ServerView view, Client client) throws Exception {
            this(view, "backend", client);
        }

        Login(ServerView view, String server, Client client) throws Exception {
            VelocityServerConnection backend = new VelocityServerConnection(new VelocityRegisteredServer(null,
                    new ServerInfo(server, InetSocketAddress.createUnresolved("backend", 25565))), null, client.player, null);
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
            channel.pipeline().addLast(new BackendLogins(() -> SECRET, name -> view, name -> spoken, new Spaces(SPACE, LOBBY, () -> MOD_TAGS),
                    (player, name) -> reconnects.add(name), informationForwarded));
            channel.pipeline().addLast(Connections.HANDLER, end);
            MinecraftConnection connection = connection(channel, client.player.getProtocolVersion());
            connection.setAssociation(backend);
            channel.pipeline().addLast(connection);
            connection.setActiveSessionHandler(StateRegistry.LOGIN, handler);
        }

        String sentAddress() {
            return sentAddress("mc.test");
        }

        String sentAddress(String fromVelocity) {
            HandshakePacket handshake = new HandshakePacket();
            handshake.setServerAddress(fromVelocity);
            channel.writeOutbound(handshake);
            return ((HandshakePacket) channel.readOutbound()).getServerAddress();
        }

        IdentifiedKey sentKey() {
            sentAddress();
            channel.writeOutbound(new ServerLoginPacket("Steve", PLAYER_KEY));
            return ((ServerLoginPacket) channel.readOutbound()).getPlayerKey();
        }

        void ask(int id, String about, byte... data) {
            ByteBuf query = Unpooled.buffer();
            ProtocolUtils.writeVarInt(query, HeldLogin.QUERY);
            ProtocolUtils.writeVarInt(query, id);
            ProtocolUtils.writeString(query, about);
            channel.writeInbound(query.writeBytes(data));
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

        /** Takes one packet from the server and gives the proxy's own answer to it, null without one. */
        String exchange(String packet) {
            channel.writeInbound(Unpooled.wrappedBuffer(ByteBufUtil.decodeHexDump(packet)));
            ByteBuf answer = channel.readOutbound();
            if (answer == null) {
                return null;
            }
            assertEq("the answer is sent with its length", answer.readableBytes() - 1, (int) answer.readByte());
            assertEq("and marked as uncompressed", (byte) 0, answer.readByte());
            return ByteBufUtil.hexDump(answer);
        }

        /** What the player's side of the proxy gets for a packet of the server. */
        String receives(String packet) {
            exchange(packet);
            return last();
        }

        String last() {
            return ByteBufUtil.hexDump((ByteBuf) received.getLast());
        }

        /** Enters the server, with Velocity's own decoder in the pipeline. */
        void play() {
            MinecraftDecoder decoder = new MinecraftDecoder(ProtocolUtils.Direction.CLIENTBOUND);
            channel.pipeline().replace(Connections.MINECRAFT_DECODER, Connections.MINECRAFT_DECODER, decoder);
            succeed();
            MinecraftConnection connection = channel.pipeline().get(MinecraftConnection.class);
            decoder.setProtocolVersion(connection.getProtocolVersion());
            connection.setState(StateRegistry.PLAY);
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
