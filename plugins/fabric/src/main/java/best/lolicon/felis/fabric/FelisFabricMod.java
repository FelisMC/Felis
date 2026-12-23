package best.lolicon.felis.fabric;

import best.lolicon.felis.link.LinkCommand;

import com.mojang.logging.LogUtils;
import net.fabricmc.api.DedicatedServerModInitializer;
import net.fabricmc.fabric.api.command.v2.CommandRegistrationCallback;
import net.fabricmc.loader.api.FabricLoader;
import org.slf4j.Logger;

import java.io.IOException;

/** Serves {@code /link} on a dedicated server, and leaves it unregistered without a link config. */
public final class FelisFabricMod implements DedicatedServerModInitializer {
    private static final Logger LOGGER = LogUtils.getLogger();

    @Override
    public void onInitializeServer() {
        try {
            LinkCommand link = new LinkCommand(
                    FabricLoader.getInstance().getConfigDir().resolve("felis-link.properties"), LOGGER::warn);
            CommandRegistrationCallback.EVENT.register((dispatcher, registry, environment) -> link.register(dispatcher));
            LOGGER.info("Felis link ready; /link will be registered.");
        } catch (IOException e) {
            LOGGER.error("Felis link disabled: {}", e.getMessage());
        }
    }
}
