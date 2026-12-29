package best.lolicon.felis.velocity;

import com.velocitypowered.api.network.ProtocolVersion;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.crypto.IdentifiedKey;
import com.velocitypowered.proxy.crypto.EncryptionUtils;
import com.velocitypowered.proxy.crypto.IdentifiedKeyImpl;
import com.velocitypowered.proxy.network.ConnectionManager;
import com.velocitypowered.proxy.network.Connections;
import com.velocitypowered.proxy.network.ServerChannelInitializerHolder;
import com.velocitypowered.proxy.protocol.ProtocolUtils;
import com.velocitypowered.proxy.protocol.packet.EncryptionRequestPacket;
import com.velocitypowered.proxy.protocol.packet.EncryptionResponsePacket;
import com.velocitypowered.proxy.protocol.packet.ServerLoginPacket;
import io.netty.buffer.ByteBuf;
import io.netty.buffer.Unpooled;
import io.netty.channel.Channel;
import io.netty.channel.ChannelDuplexHandler;
import io.netty.channel.ChannelHandlerContext;
import io.netty.channel.ChannelInitializer;
import io.netty.channel.ChannelPromise;
import io.netty.handler.codec.DecoderException;

import java.nio.ByteBuffer;
import java.security.GeneralSecurityException;
import javax.crypto.Cipher;

/** Lets clients of 1.19 to 1.19.2 whose chat key Mojang did not sign log in as if they had none, because Velocity refuses such a key. */
final class UnsignedKey extends ChannelDuplexHandler {
    private IdentifiedKey key; // what the client signs its answer to the encryption request with
    private EncryptionRequestPacket request;

    static void install(ProxyServer proxy) throws ReflectiveOperationException {
        ServerChannelInitializerHolder holder =
                ((ConnectionManager) BackendLogins.connectionManager().get(proxy)).getServerChannelInitializer();
        ChannelInitializer<Channel> stock = holder.get();
        holder.set(new ChannelInitializer<>() {
            @Override
            protected void initChannel(Channel channel) {
                channel.pipeline().addLast(stock);
                channel.pipeline().addBefore(Connections.HANDLER, null, new UnsignedKey());
            }
        });
    }

    @Override
    public void channelRead(ChannelHandlerContext ctx, Object msg) throws Exception {
        if (msg instanceof ServerLoginPacket login) {
            if (login.getPlayerKey() == null || signedByMojang(login)) {
                ctx.pipeline().remove(this);
            } else {
                key = login.getPlayerKey();
                login.setPlayerKey(null);
            }
        }
        if (msg instanceof EncryptionResponsePacket answer && request != null) {
            ctx.pipeline().remove(this);
            ctx.fireChannelRead(isSigned(answer) ? withoutSignature(answer) : answer);
            return;
        }
        ctx.fireChannelRead(msg);
    }

    @Override
    public void write(ChannelHandlerContext ctx, Object msg, ChannelPromise promise) throws Exception {
        if (msg instanceof EncryptionRequestPacket sent) {
            request = sent;
        }
        super.write(ctx, msg, promise);
    }

    private static boolean signedByMojang(ServerLoginPacket login) {
        IdentifiedKey key = login.getPlayerKey();
        if (key.hasExpired()) {
            return false;
        }
        try {
            return key.getKeyRevision() == IdentifiedKey.Revision.LINKED_V2 && key instanceof IdentifiedKeyImpl linked
                    ? linked.internalAddHolder(login.getHolderUuid())
                    : key.isSignatureValid();
        } catch (IllegalArgumentException malformed) {
            return false;
        }
    }

    private boolean isSigned(EncryptionResponsePacket answer) {
        try {
            byte[] salt = ByteBuffer.allocate(Long.BYTES).putLong(answer.getSalt()).array();
            return key.verifyDataSignature(answer.getVerifyToken(), request.getVerifyToken(), salt);
        } catch (DecoderException noSalt) {
            return false;
        }
    }

    /** The answer of a client without a key: the token encrypted for the proxy in place of a signature over it. */
    private EncryptionResponsePacket withoutSignature(EncryptionResponsePacket answer) throws GeneralSecurityException {
        Cipher rsa = Cipher.getInstance("RSA");
        rsa.init(Cipher.ENCRYPT_MODE, EncryptionUtils.parseRsaPublicKey(request.getPublicKey()));
        ByteBuf plain = Unpooled.buffer();
        ProtocolUtils.writeByteArray(plain, answer.getSharedSecret());
        plain.writeBoolean(true);
        ProtocolUtils.writeByteArray(plain, rsa.doFinal(request.getVerifyToken()));
        EncryptionResponsePacket unsigned = new EncryptionResponsePacket();
        unsigned.decode(plain, ProtocolUtils.Direction.SERVERBOUND, ProtocolVersion.MINECRAFT_1_19);
        return unsigned;
    }
}
