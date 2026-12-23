package best.lolicon.felis.velocity;

import best.lolicon.felis.link.OpLoginView;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;

import java.util.List;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicLong;

public final class OpApprovalTest {

    private static final long TTL = 300_000L;
    private static final UUID ADMIN = UUID.fromString("00000000-0000-0000-0000-00000000000a");
    private static final UUID OTHER = UUID.fromString("00000000-0000-0000-0000-00000000000b");

    private static int checks;

    public static void main(String[] args) {
        cardButtonCannotApprove();
        onlyTheShownNumberApproves();
        System.out.println("OpApprovalTest OK (" + checks + " checks)");
    }

    private static void cardButtonCannotApprove() {
        OpLoginView req = new OpLoginView("alice", "alice@example.net", "203.0.113.9", "Firefox/140.0", null);
        List<Component> card = OpApprovalCard.lines(req, "abc123", "4821", false, 0);
        ClickEvent click = card.get(card.size() - 1).children().get(0).clickEvent();
        assertEq("the button only fills the chat box", ClickEvent.Action.SUGGEST_COMMAND, click.action());
        assertEq("the button stops before the name and the number", "/felis web op approve abc123 ",
                ((ClickEvent.Payload.Text) click.payload()).value());
    }

    private static void onlyTheShownNumberApproves() {
        AtomicLong now = new AtomicLong(1_000L);
        OpConfirmations book = new OpConfirmations(TTL, now::get);
        assertEq("nothing shown yet", false, book.redeem(ADMIN, "abc123", "0000"));

        String number = book.issue(ADMIN, "abc123");
        assertEq("another player's attempt", false, book.redeem(OTHER, "abc123", number));
        assertEq("the shown number", true, book.redeem(ADMIN, "abc123", number));
        assertEq("the same number again", false, book.redeem(ADMIN, "abc123", number));

        number = book.issue(ADMIN, "abc123");
        assertEq("a number shown for another sign-in", false, book.redeem(ADMIN, "def456", number));

        number = book.issue(ADMIN, "abc123");
        assertEq("a wrong number", false, book.redeem(ADMIN, "abc123", number + "0"));
        assertEq("the right number after a wrong one", false, book.redeem(ADMIN, "abc123", number));

        number = book.issue(ADMIN, "abc123");
        now.addAndGet(TTL);
        assertEq("an expired number", false, book.redeem(ADMIN, "abc123", number));
    }

    private static void assertEq(String what, Object want, Object got) {
        if (!want.equals(got)) {
            throw new AssertionError(what + " = " + got + ", want " + want);
        }
        checks++;
    }
}
