package best.lolicon.felis.link;

import com.mojang.brigadier.CommandDispatcher;
import net.minecraft.commands.CommandSourceStack;
import net.minecraft.commands.Commands;
import net.minecraft.network.chat.Component;
import net.minecraft.server.level.ServerPlayer;

import java.io.IOException;
import java.nio.file.Path;
import java.util.UUID;
import java.util.concurrent.Executors;
import java.util.function.Consumer;

/** The {@code /link} command of the Fabric, Forge and NeoForge mods. */
public final class LinkCommand {
    private final ModLink link;

    /** warn writes a warning to the server log. */
    public LinkCommand(Path configFile, Consumer<String> warn) throws IOException {
        FelisApiClient api = new FelisApiClient(LinkConfigLoader.load(configFile));
        this.link = new ModLink(api, Executors.newSingleThreadExecutor(LinkCommand::ioThread), warn);
    }

    public void register(CommandDispatcher<CommandSourceStack> dispatcher) {
        dispatcher.register(Commands.literal("link").executes(ctx -> link.run(new Caller(ctx.getSource()))));
    }

    private static Thread ioThread(Runnable task) {
        Thread thread = new Thread(task, "felis-link-io");
        thread.setDaemon(true);
        return thread;
    }

    private record Caller(CommandSourceStack source) implements ModLink.Source {
        @Override
        public UUID player() {
            ServerPlayer player = source.getPlayer();
            return player != null ? player.getUUID() : null;
        }

        @Override
        public boolean onlineMode() {
            return source.getServer().usesAuthentication();
        }

        @Override
        public void fail(String line) {
            source.sendFailure(Component.literal(line));
        }

        @Override
        public void tell(String line) {
            source.sendSystemMessage(Component.literal(line));
        }

        @Override
        public void onServerThread(Runnable task) {
            source.getServer().execute(task);
        }
    }
}
