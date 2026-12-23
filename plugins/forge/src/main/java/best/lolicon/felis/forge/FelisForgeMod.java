package best.lolicon.felis.forge;

import best.lolicon.felis.link.LinkCommand;

import com.mojang.logging.LogUtils;
import net.minecraftforge.common.MinecraftForge;
import net.minecraftforge.event.RegisterCommandsEvent;
import net.minecraftforge.fml.common.Mod;
import net.minecraftforge.fml.loading.FMLPaths;
import org.slf4j.Logger;

import java.io.IOException;

/** Serves {@code /link}, and leaves it unregistered without a link config. */
@Mod("felis_link")
public final class FelisForgeMod {
    private static final Logger LOGGER = LogUtils.getLogger();

    public FelisForgeMod() {
        try {
            LinkCommand link = new LinkCommand(FMLPaths.CONFIGDIR.get().resolve("felis-link.properties"), LOGGER::warn);
            MinecraftForge.EVENT_BUS.addListener((RegisterCommandsEvent event) -> link.register(event.getDispatcher()));
            LOGGER.info("Felis link ready; /link will be registered.");
        } catch (IOException e) {
            LOGGER.error("Felis link disabled: {}", e.getMessage());
        }
    }
}
