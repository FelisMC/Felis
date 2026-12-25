package best.lolicon.felis.limbo;

import best.lolicon.felis.link.ExperienceConfig;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.event.HoverEvent;
import net.kyori.adventure.text.format.NamedTextColor;
import net.kyori.adventure.text.format.TextDecoration;

import java.util.ArrayList;
import java.util.List;

/** Renders the login notice in chat: the bind code, the clickable login page and the browser reminder. */
final class LoginNotice {

    private LoginNotice() {
    }

    static List<Component> lines(String code, String url, ExperienceConfig settings) {
        List<Component> lines = new ArrayList<>();
        lines.add(Component.text(settings.text("bookHeading", "Felis 登录 / Login"), NamedTextColor.YELLOW));
        lines.add(Component.text("绑定码 / Code: ", NamedTextColor.GRAY)
                .append(Component.text(code, NamedTextColor.GOLD)
                        .clickEvent(ClickEvent.copyToClipboard(code))
                        .hoverEvent(HoverEvent.showText(Component.text("点击复制 / Click to copy")))));
        if (url == null) {
            lines.add(Component.text("在 Felis 面板中输入绑定码。/ Enter the code in the Felis panel.", NamedTextColor.GRAY));
        } else {
            ClickEvent open = ClickEvent.openUrl(url);
            lines.add(Component.text(settings.text("bookAction", "▶ 点此打开登录页 / Open login page"), NamedTextColor.AQUA)
                    .clickEvent(open));
            lines.add(Component.text(url, NamedTextColor.AQUA, TextDecoration.UNDERLINED).clickEvent(open));
        }
        lines.add(Component.text(settings.text("bookHelp",
                "请在系统浏览器中完成登录，勿使用微信、QQ 的内置浏览器。\nUse your system browser, not the one inside WeChat or QQ."),
                NamedTextColor.GRAY));
        return lines;
    }
}
