package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.crypto.IdentifiedKey;
import com.velocitypowered.proxy.crypto.EncryptionUtils;
import com.velocitypowered.proxy.crypto.IdentifiedKeyImpl;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.ServerChannelInitializerHolder;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.packet.EncryptionRequestPacket;
import com.velocitypowered.proxy.protocol.packet.EncryptionResponsePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.Unpooled;
import io.netty.channel.embedded.EmbeddedChannel;

import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.PrivateKey;
import java.security.Signature;
import java.time.Instant;
import java.util.Arrays;
import java.util.List;
import java.util.Objects;
import java.util.UUID;
import javax.crypto.Cipher;

// Runs against the Velocity build the proxy image ships, whose internals the plugin relies on.
public final class UnsignedKeyTest {
    private static final UUID STEVE = UUID.fromString("8667ba71-b85a-4004-af54-457a9734eed7");
    private static final byte[] TOKEN = {1, 2, 3, 4};
    private static final byte[] SECRET = "sixteen byte key".getBytes(StandardCharsets.UTF_8);
    private static final long TOMORROW = Instant.now().plusSeconds(86_400).toEpochMilli();

    private static int checks;

    public static void main(String[] args) throws Exception {
        assertEq("the proxy keeps the initializer of players' connections", ServerChannelInitializerHolder.class,
                ConnectionManager.class.getMethod("getServerChannelInitializer").getReturnType());
        KeyPair proxy = rsa(1024);
        KeyPair client = rsa(2048);
        for (IdentifiedKey.Revision revision : List.of(IdentifiedKey.Revision.GENERIC_V1, IdentifiedKey.Revision.LINKED_V2)) {
            for (byte[] signature : List.of(new byte[1], new byte[512])) {
                String what = revision + ", signature of " + signature.length + " bytes: ";
                EmbeddedChannel channel = new EmbeddedChannel(new UnsignedKey());
                IdentifiedKey key = new IdentifiedKeyImpl(revision, client.getPublic().getEncoded(), TOMORROW, signature);
                assertEq(what + "the player logs in without the key", null, loggedInWith(channel, key));
                EncryptionResponsePacket answer = answered(channel, proxy, signed(proxy, client.getPrivate()));
                assertEq(what + "the proxy finds its token", true,
                        Arrays.equals(TOKEN, EncryptionUtils.decryptRsa(proxy, answer.getVerifyToken())));
                assertEq(what + "and the secret", true,
                        Arrays.equals(SECRET, EncryptionUtils.decryptRsa(proxy, answer.getSharedSecret())));
                assertEq(what + "nothing is left in the connection", null, channel.pipeline().get(UnsignedKey.class));
            }
        }

        EmbeddedChannel forged = new EmbeddedChannel(new UnsignedKey());
        loggedInWith(forged, new IdentifiedKeyImpl(IdentifiedKey.Revision.LINKED_V2, client.getPublic().getEncoded(), TOMORROW, new byte[1]));
        EncryptionResponsePacket foreign = signed(proxy, rsa(2048).getPrivate());
        assertEq("an answer signed with another key stays as it is", foreign, answered(forged, proxy, foreign));

        EmbeddedChannel late = new EmbeddedChannel(new UnsignedKey());
        loggedInWith(late, new IdentifiedKeyImpl(IdentifiedKey.Revision.LINKED_V2, client.getPublic().getEncoded(), TOMORROW, new byte[1]));
        EncryptionResponsePacket plain = response(encrypted(proxy, SECRET), null, encrypted(proxy, TOKEN));
        assertEq("an answer without a signature stays as it is", plain, answered(late, proxy, plain));

        IdentifiedKey mojangs = key(false);
        EmbeddedChannel genuine = new EmbeddedChannel(new UnsignedKey());
        assertEq("a key signed by Mojang stays", mojangs, loggedInWith(genuine, mojangs));
        EncryptionResponsePacket own = signed(proxy, client.getPrivate());
        assertEq("and so does the answer", own, answered(genuine, proxy, own));
        assertEq("an expired key is left out", null, loggedInWith(new EmbeddedChannel(new UnsignedKey()), key(true)));
        assertEq("a client without a key", null, loggedInWith(new EmbeddedChannel(new UnsignedKey()), null));
        System.out.println("UnsignedKeyTest OK (" + checks + " checks)");
    }

    private static IdentifiedKey key(boolean expired) {
        return Fakes.fake(IdentifiedKey.class, (method, args) -> switch (method) {
            case "hasExpired" -> expired;
            case "isSignatureValid" -> true;
            case "getKeyRevision" -> IdentifiedKey.Revision.GENERIC_V1;
            default -> Fakes.UNANSWERED;
        });
    }

    private static IdentifiedKey loggedInWith(EmbeddedChannel channel, IdentifiedKey key) {
        ServerLoginPacket login = new ServerLoginPacket("Steve", STEVE);
        login.setPlayerKey(key);
        channel.writeInbound(login);
        return ((ServerLoginPacket) channel.readInbound()).getPlayerKey();
    }

    private static EncryptionResponsePacket answered(EmbeddedChannel channel, KeyPair proxy, EncryptionResponsePacket answer) {
        EncryptionRequestPacket request = new EncryptionRequestPacket();
        request.setPublicKey(proxy.getPublic().getEncoded());
        request.setVerifyToken(TOKEN);
        channel.writeOutbound(request);
        assertEq("the request reaches the client", request, channel.readOutbound());
        channel.writeInbound(answer);
        return channel.readInbound();
    }

    private static EncryptionResponsePacket signed(KeyPair proxy, PrivateKey key) throws Exception {
        long salt = 42;
        Signature signature = Signature.getInstance("SHA256withRSA");
        signature.initSign(key);
        signature.update(TOKEN);
        signature.update(ByteBuffer.allocate(Long.BYTES).putLong(salt).array());
        return response(encrypted(proxy, SECRET), salt, signature.sign());
    }

    private static EncryptionResponsePacket response(byte[] secret, Long salt, byte[] token) {
        ByteBuf sent = Unpooled.buffer();
        ProtocolUtils.writeByteArray(sent, secret);
        sent.writeBoolean(salt == null);
        if (salt != null) {
            sent.writeLong(salt);
        }
        ProtocolUtils.writeByteArray(sent, token);
        EncryptionResponsePacket packet = new EncryptionResponsePacket();
        packet.decode(sent, ProtocolUtils.Direction.SERVERBOUND, ProtocolVersion.MINECRAFT_1_19_1);
        return packet;
    }

    private static byte[] encrypted(KeyPair proxy, byte[] content) throws Exception {
        Cipher rsa = Cipher.getInstance("RSA");
        rsa.init(Cipher.ENCRYPT_MODE, proxy.getPublic());
        return rsa.doFinal(content);
    }

    private static KeyPair rsa(int bits) throws Exception {
        KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
        generator.initialize(bits);
        return generator.generateKeyPair();
    }

    private static void assertEq(String what, Object want, Object got) {
        checks++;
        if (!Objects.equals(want, got)) {
            throw new AssertionError(what + ": want " + want + ", got " + got);
        }
    }
}
