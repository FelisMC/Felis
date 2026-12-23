package best.lolicon.felis.neoforge;

import best.lolicon.felis.link.LinkCommand;

import com.mojang.logging.LogUtils;
import net.neoforged.fml.common.Mod;
import net.neoforged.fml.loading.FMLPaths;
import net.neoforged.neoforge.common.NeoForge;
import net.neoforged.neoforge.event.RegisterCommandsEvent;
import org.slf4j.Logger;

import java.io.IOException;

/** Serves {@code /link}, and leaves it unregistered without a link config. */
@Mod("felis_link")
public final class FelisNeoForgeMod {
    private static final Logger LOGGER = LogUtils.getLogger();

    public FelisNeoForgeMod() {
        try {
            LinkCommand link = new LinkCommand(FMLPaths.CONFIGDIR.get().resolve("felis-link.properties"), LOGGER::warn);
            NeoForge.EVENT_BUS.addListener((RegisterCommandsEvent event) -> link.register(event.getDispatcher()));
            LOGGER.info("Felis link ready; /link will be registered.");
        } catch (IOException e) {
            LOGGER.error("Felis link disabled: {}", e.getMessage());
        }
    }
}
