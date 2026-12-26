package best.lolicon.felis.link;

/** Milliseconds since the plugin started; unlike the wall clock it never jumps when the host's time is corrected. */
public final class MonotonicClock {
    private static final long START_NANOS = System.nanoTime();

    private MonotonicClock() {
    }

    public static long millis() {
        return (System.nanoTime() - START_NANOS) / 1_000_000L;
    }
}
