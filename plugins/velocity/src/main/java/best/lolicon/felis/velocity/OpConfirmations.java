package best.lolicon.felis.velocity;

import java.security.SecureRandom;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.LongSupplier;

// A backend can make one click run any command but never sees proxy messages, so approval needs a number only the proxy showed.
final class OpConfirmations {
    private final Map<UUID, Pending> pending = new ConcurrentHashMap<>();
    private final SecureRandom random = new SecureRandom();
    private final long ttlMillis;
    private final LongSupplier clock;

    OpConfirmations(long ttlMillis, LongSupplier clock) {
        this.ttlMillis = ttlMillis;
        this.clock = clock;
    }

    /** Returns the number to show the approver for this request, replacing any earlier one. */
    String issue(UUID approver, String requestId) {
        String number = String.format(Locale.ROOT, "%04d", random.nextInt(10_000));
        pending.put(approver, new Pending(requestId, number, clock.getAsLong() + ttlMillis));
        return number;
    }

    /** Spends the approver's number on one attempt, right or wrong. */
    boolean redeem(UUID approver, String requestId, String number) {
        Pending shown = pending.remove(approver);
        return shown != null && clock.getAsLong() < shown.expiresAt()
                && shown.requestId().equals(requestId) && shown.number().equals(number);
    }

    void forget(UUID approver) {
        pending.remove(approver);
    }

    private record Pending(String requestId, String number, long expiresAt) {}
}
