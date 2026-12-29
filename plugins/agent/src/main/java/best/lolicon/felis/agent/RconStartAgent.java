package best.lolicon.felis.agent;

import java.io.ByteArrayInputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.lang.instrument.ClassFileTransformer;
import java.lang.instrument.Instrumentation;
import java.security.ProtectionDomain;
import java.util.Arrays;

/** Makes Minecraft before 1.16 mark an RCON thread as running before it starts, because a thread that finds the mark missing ends at once. */
public final class RconStartAgent implements ClassFileTransformer {
    private static final int ANY = -1;

    // this.thread.start(); this.running = true; return;
    private static final int[] START_THEN_MARK = {0x2a, 0xb4, ANY, ANY, 0xb6, ANY, ANY, 0x2a, 0x04, 0xb5, ANY, ANY, 0xb1};
    private static final int START_LENGTH = 7;
    private static final int MARK_LENGTH = 5;
    private static final int METHOD_INDEX = 5;

    /** Every such thread is named "<client> #<number>". */
    private static final String NAME_PART = " #";

    public static void premain(String args, Instrumentation instrumentation) {
        instrumentation.addTransformer(new RconStartAgent());
    }

    @Override
    public byte[] transform(ClassLoader loader, String name, Class<?> redefined, ProtectionDomain domain, byte[] file) {
        for (int at = 0; at <= file.length - START_THEN_MARK.length; at++) {
            if (matches(file, at) && startsNumberedThread(file, unsignedShort(file, at + METHOD_INDEX))) {
                byte[] marked = file.clone();
                System.arraycopy(file, at + START_LENGTH, marked, at, MARK_LENGTH);
                System.arraycopy(file, at, marked, at + MARK_LENGTH, START_LENGTH);
                return marked;
            }
        }
        return null;
    }

    private static boolean matches(byte[] file, int at) {
        for (int i = 0; i < START_THEN_MARK.length; i++) {
            if (START_THEN_MARK[i] != ANY && START_THEN_MARK[i] != (file[at + i] & 0xff)) {
                return false;
            }
        }
        return true;
    }

    private static boolean startsNumberedThread(byte[] file, int method) {
        Object[] constants = constants(file);
        int[] owner = (int[]) constants[((int[]) constants[method])[0]];
        int[] nameAndType = (int[]) constants[((int[]) constants[method])[1]];
        return "java/lang/Thread".equals(constants[owner[0]])
                && "start".equals(constants[nameAndType[0]])
                && Arrays.asList(constants).contains(NAME_PART);
    }

    /** Reads the constant pool: a String for each text, and the indexes that a class, member or name refers to. */
    private static Object[] constants(byte[] file) {
        try (DataInputStream in = new DataInputStream(new ByteArrayInputStream(file, 8, file.length - 8))) {
            Object[] constants = new Object[in.readUnsignedShort()];
            for (int i = 1; i < constants.length; i++) {
                switch (in.readUnsignedByte()) {
                    case 1: // Utf8
                        constants[i] = in.readUTF();
                        break;
                    case 3: // Integer
                    case 4: // Float
                        in.readInt();
                        break;
                    case 5: // Long, which takes two entries
                    case 6: // Double, which takes two entries
                        in.readLong();
                        i++;
                        break;
                    case 7: // Class
                    case 8: // String
                    case 16: // MethodType
                    case 19: // Module
                    case 20: // Package
                        constants[i] = new int[] {in.readUnsignedShort()};
                        break;
                    case 15: // MethodHandle
                        in.readUnsignedByte();
                        in.readUnsignedShort();
                        break;
                    default: // two indexes
                        constants[i] = new int[] {in.readUnsignedShort(), in.readUnsignedShort()};
                }
            }
            return constants;
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private static int unsignedShort(byte[] file, int at) {
        return (file[at] & 0xff) << 8 | file[at + 1] & 0xff;
    }
}
