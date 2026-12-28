package best.lolicon.felis.velocity;

import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.command.CommandExecuteEvent;
import com.velocitypowered.api.event.command.PlayerAvailableCommandsEvent;
import com.velocitypowered.api.proxy.Player;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.format.NamedTextColor;

import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Predicate;

/** Tells a player who types /menu on a server without that command that the server menu opens in the lobby. */
public final class MenuHint {
    private static final String COMMAND = "menu";

    private final Predicate<String> applies;
    // The server whose command list, last sent to the player, had no /menu.
    private final Map<UUID, String> withoutMenu = new ConcurrentHashMap<>();

    /** applies tells whether the hint is useful on the named server. */
    MenuHint(Predicate<String> applies) {
        this.applies = applies;
    }

    @Subscribe
    public void onAvailableCommands(PlayerAvailableCommandsEvent event) {
        Player player = event.getPlayer();
        if (event.getRootNode().getChild(COMMAND) != null) {
            withoutMenu.remove(player.getUniqueId());
            return;
        }
        player.getCurrentServer().ifPresent(on ->
                withoutMenu.put(player.getUniqueId(), on.getServerInfo().getName()));
    }

    // The command still reaches the server, because a plugin there may handle /menu without listing it.
    @Subscribe
    public void onCommand(CommandExecuteEvent event) {
        if (!(event.getCommandSource() instanceof Player player) || !COMMAND.equalsIgnoreCase(event.getCommand().strip())) {
            return;
        }
        String server = withoutMenu.get(player.getUniqueId());
        boolean there = player.getCurrentServer()
                .filter(on -> on.getServerInfo().getName().equals(server))
                .isPresent();
        if (!there || !applies.test(server)) {
            return;
        }
        player.sendMessage(Component.text(
                        FelisVelocityPlugin.zh(player)
                                ? "服务器菜单在大厅中打开。输入 /felis lobby 回到大厅。"
                                : "The server menu opens in the lobby. Type /felis lobby to return there.",
                        NamedTextColor.GRAY)
                .clickEvent(ClickEvent.runCommand("/felis lobby")));
    }

    void forget(UUID id) {
        withoutMenu.remove(id);
    }
}
