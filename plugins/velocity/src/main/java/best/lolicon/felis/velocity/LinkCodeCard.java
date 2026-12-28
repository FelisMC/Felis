package best.lolicon.felis.velocity;

import best.lolicon.felis.link.LinkCode;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.event.HoverEvent;
import net.kyori.adventure.text.format.NamedTextColor;
import net.kyori.adventure.text.format.TextDecoration;

import java.util.List;

final class LinkCodeCard {

    private LinkCodeCard() {
    }

    /** lines renders the reply; panelUrl is null when felis-api minted none. */
    static List<Component> lines(String code, String panelUrl, boolean zh) {
        Component codeLine = Component.text(zh ? "你的绑定码：" : "Your link code: ", NamedTextColor.GREEN)
                .append(Component.text(code, NamedTextColor.YELLOW)
                        .clickEvent(ClickEvent.copyToClipboard(code))
                        .hoverEvent(HoverEvent.showText(Component.text(zh ? "点击复制" : "Click to copy"))));
        if (panelUrl == null) {
            return List.of(codeLine, Component.text(
                    zh ? "在 Felis 面板 → 账户 中输入它完成绑定（10 分钟内有效）。"
                       : "Enter it in the Felis panel → Account to finish linking (valid for 10 minutes).",
                    NamedTextColor.GRAY));
        }
        Component intro = Component.text(
                zh ? "在这里输入它完成绑定（10 分钟内有效）："
                   : "Enter it here to finish linking (valid for 10 minutes):", NamedTextColor.GRAY);
        Component address = Component.text("  ").append(link(panelUrl, zh));
        if (!LinkCode.certificateMayWarn(panelUrl)) {
            return List.of(codeLine, intro, address);
        }
        return List.of(codeLine, intro, address, Component.text(
                zh ? "浏览器提示证书不受信任时，核对地址与上面一致，再选择「高级」并继续访问。"
                   : "If the browser warns about the certificate, check that the address matches the one above, "
                     + "then choose Advanced and continue.",
                NamedTextColor.GRAY));
    }

    static Component link(String url, boolean zh) {
        return Component.text(url, NamedTextColor.AQUA, TextDecoration.UNDERLINED)
                .clickEvent(ClickEvent.openUrl(url))
                .hoverEvent(HoverEvent.showText(Component.text(
                        zh ? "点击在浏览器中打开" : "Click to open it in your browser")));
    }
}
