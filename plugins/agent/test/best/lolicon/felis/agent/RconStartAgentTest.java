package best.lolicon.felis.agent;

/** Runs under the agent and records what each thread sees at the moment it starts. */
public final class RconStartAgentTest {

    public static void main(String[] args) {
        RconThread rcon = new RconThread("RCON Client");
        rcon.start();
        assertEq("an RCON thread is marked as running before it starts", true, rcon.seen);
        assertEq("an RCON thread is still marked after it started", true, rcon.running);

        OtherThread other = new OtherThread();
        other.start();
        assertEq("any other class keeps its order", false, other.seen);
        System.out.println("RconStartAgentTest OK");
    }

    /** Has the statements and the thread name of Minecraft's base class for RCON threads. */
    private static final class RconThread {
        private final String client;
        private Thread thread;
        private boolean running;
        private boolean seen;

        RconThread(String client) {
            this.client = client;
        }

        void start() {
            this.thread = new Thread(client + " #" + 1) {
                @Override
                public void start() {
                    seen = running;
                }
            };
            begin();
        }

        private void begin() {
            this.thread.start();
            this.running = true;
        }
    }

    private static final class OtherThread {
        private final Thread thread = new Thread("worker") {
            @Override
            public void start() {
                seen = running;
            }
        };
        private boolean running;
        private boolean seen;

        void start() {
            this.thread.start();
            this.running = true;
        }
    }

    private static void assertEq(String what, boolean want, boolean got) {
        if (want != got) {
            throw new AssertionError(what + ": want " + want + ", got " + got);
        }
    }
}
