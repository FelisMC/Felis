package best.lolicon.felis.paper;

import best.lolicon.felis.link.ControlFrame;

import java.util.HashMap;
import java.util.List;
import java.util.Map;

final class MenuTiles {

    /** What a click on the tile does. */
    enum Kind { CLAIM, JOIN, WAKE, LOCKED }

    /** One tile's content; each of {@code notes} is a lore line: why a tile is locked, or what claiming means. */
    record Tile(Kind kind, String action, boolean mine, List<String> notes) {
    }

    // Verdicts returned by felis-api menu-access.
    static final String OWNER = "owner";
    static final String RETIRING = "retiring";
    static final String START_FAILED = "start_failed";
    static final String LINK_UNCONFIRMED = "link_unconfirmed";
    static final String OWNER_ONLY = "owner_only";
    static final String ALLOWLIST = "allowlist";

    private static final String PHASE_HIBERNATED = "Hibernated";

    private MenuTiles() {
    }

    static Tile tile(ControlFrame status, String verdict, boolean zh) {
        boolean mine = OWNER.equals(verdict);
        if (status.ready()) {
            return new Tile(Kind.JOIN, zh ? "加入" : "Join", mine, List.of());
        }
        if (status.claimable()) {
            return new Tile(Kind.CLAIM, zh ? "认领并启动" : "Claim & Start", false, claimNotes(zh));
        }
        List<String> reason = lockReason(verdict, zh);
        if (!reason.isEmpty()) {
            return new Tile(Kind.LOCKED, zh ? "无法启动" : "Can't start", mine, reason);
        }
        if (PHASE_HIBERNATED.equals(status.phase())) {
            return new Tile(Kind.WAKE, zh ? "唤醒" : "Resume", mine, List.of());
        }
        return new Tile(Kind.WAKE, zh ? "启动" : "Start", mine, List.of());
    }

    /** Returns the frame a click sends, or null for a locked tile (see {@link #chatReason}). */
    static ControlFrame click(Tile tile, String player, String server) {
        switch (tile.kind()) {
            case CLAIM:
                return ControlFrame.claimRequest(player, server);
            case LOCKED:
                return null;
            default:
                // Join and Start are both a wake: the proxy joins a server that is up.
                return ControlFrame.wakeRequest(player, server);
        }
    }

    /** Returns a locked tile's reason as one sentence. */
    static String chatReason(Tile tile, boolean zh) {
        return zh ? String.join("；", tile.notes()) + "。" : String.join(". ", tile.notes()) + ".";
    }

    private static List<String> claimNotes(boolean zh) {
        return zh ? List.of("点击后这台服务器归你所有，计入你的配额", "想退还时须在面板中放弃服务器，世界会被归档")
                  : List.of("Clicking makes this server yours and counts it in your quota",
                          "To give it back, use Give up in the panel; its world is then archived");
    }

    // Empty when the verdict does not refuse the wake.
    private static List<String> lockReason(String verdict, boolean zh) {
        if (verdict == null) {
            return List.of();
        }
        switch (verdict) {
            case RETIRING:
                return zh ? List.of("这台服务器已被放弃或正在删除", "不能再启动")
                          : List.of("This server was given up or is being deleted", "It can't be started");
            case START_FAILED:
                return zh ? List.of("启动失败或崩溃后已停止", "需要在 Felis 面板中处理")
                          : List.of("It failed to start or crashed", "It needs a fix in the Felis panel");
            case LINK_UNCONFIRMED:
                return zh ? List.of("此游戏账号尚未在游戏内确认", "请运行 /link，并在 Felis 面板中输入绑定码")
                          : List.of("This game account is not confirmed in game", "Run /link and enter the code in the Felis panel");
            case OWNER_ONLY:
                return startRefused(zh ? "只有服主、协作者和管理员能启动这台服务器"
                                       : "Only its owner, collaborators and administrators can start it", zh);
            case ALLOWLIST:
                return startRefused(zh ? "你不在这台服务器的唤醒名单上" : "You're not on its wake list", zh);
            default:
                return List.of();
        }
    }

    // An owner whose game account is not linked yet gets these verdicts too, hence the /link line.
    private static List<String> startRefused(String why, boolean zh) {
        return zh ? List.of(why, "服务器运行时可以直接加入（开启白名单时除外）", "如果这是你的服务器，请先运行 /link 关联面板账户")
                  : List.of(why, "You can join while it's running, unless its whitelist is on",
                          "If it's yours, run /link first to link your panel account");
    }

    /** Maps a ListUpdate's verdicts to server → verdict, skipping servers with none. */
    static Map<String, String> accessByName(ControlFrame list) {
        Map<String, String> out = new HashMap<>();
        List<String> names = list.servers();
        List<String> access = list.access();
        for (int i = 0; i < names.size() && i < access.size(); i++) {
            if (!access.get(i).isEmpty()) {
                out.put(names.get(i), access.get(i));
            }
        }
        return out;
    }
}
