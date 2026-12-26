package best.lolicon.felis.paper;

import best.lolicon.felis.link.Control;
import best.lolicon.felis.link.ExperienceConfig;
import io.papermc.paper.event.player.PlayerFlowerPotManipulateEvent;
import io.papermc.paper.event.player.PlayerOpenSignEvent;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.event.ClickEvent;
import net.kyori.adventure.text.event.HoverEvent;
import net.kyori.adventure.text.format.NamedTextColor;
import net.kyori.adventure.text.format.TextDecoration;
import org.bukkit.Difficulty;
import org.bukkit.GameMode;
import org.bukkit.GameRules;
import org.bukkit.Material;
import org.bukkit.World;
import org.bukkit.block.Block;
import org.bukkit.entity.Entity;
import org.bukkit.entity.ItemFrame;
import org.bukkit.entity.Player;
import org.bukkit.entity.Projectile;
import org.bukkit.event.EventHandler;
import org.bukkit.event.EventPriority;
import org.bukkit.event.Listener;
import org.bukkit.event.block.Action;
import org.bukkit.event.block.BlockBreakEvent;
import org.bukkit.event.block.BlockBurnEvent;
import org.bukkit.event.block.BlockIgniteEvent;
import org.bukkit.event.block.BlockPlaceEvent;
import org.bukkit.event.entity.EntityDamageByEntityEvent;
import org.bukkit.event.entity.EntityDamageEvent;
import org.bukkit.event.entity.EntityPlaceEvent;
import org.bukkit.event.entity.FoodLevelChangeEvent;
import org.bukkit.event.hanging.HangingBreakByEntityEvent;
import org.bukkit.event.hanging.HangingPlaceEvent;
import org.bukkit.event.player.PlayerArmorStandManipulateEvent;
import org.bukkit.event.player.PlayerBucketEmptyEvent;
import org.bukkit.event.player.PlayerBucketFillEvent;
import org.bukkit.event.player.PlayerInteractEntityEvent;
import org.bukkit.event.player.PlayerInteractEvent;
import org.bukkit.event.player.PlayerJoinEvent;
import org.bukkit.event.player.PlayerRegisterChannelEvent;
import org.bukkit.event.player.PlayerTakeLecternBookEvent;
import org.bukkit.event.vehicle.VehicleDestroyEvent;
import org.bukkit.event.world.WorldLoadEvent;

import java.util.logging.Level;
import java.util.logging.Logger;

/** Keeps the lobby peaceful and unchanged by players without BUILD_PERMISSION; felis-experience.json overrides each default. */
final class LobbyGuard implements Listener {

    /** Lets a player build in the lobby (default: ops). */
    static final String BUILD_PERMISSION = "felis.lobby.build";

    private static final long NOON = 6000L;

    private final Logger log;
    private final ExperienceConfig settings;
    private final Difficulty difficulty;
    private final GameMode gameMode;

    LobbyGuard(Logger log, ExperienceConfig settings) {
        this.log = log;
        this.settings = settings;
        this.difficulty = choice(Difficulty.class, "difficulty", Difficulty.PEACEFUL);
        this.gameMode = choice(GameMode.class, "gameMode", GameMode.ADVENTURE);
    }

    private <E extends Enum<E>> E choice(Class<E> type, String key, E fallback) {
        String name = settings.text(key, fallback.name());
        for (E value : type.getEnumConstants()) {
            if (value.name().equals(name)) {
                return value;
            }
        }
        log.warning("unknown " + key + " '" + name + "' in the lobby settings; using " + fallback);
        return fallback;
    }

    boolean guarded(Player player) {
        return settings.flag("protectBuild", true) && !player.hasPermission(BUILD_PERMISSION);
    }

    /** Applies the world rules; a rule the server version refuses is logged and never disables the plugin. */
    void protect(World world) {
        try {
            applyRules(world);
        } catch (RuntimeException | LinkageError e) {
            log.log(Level.WARNING, "could not apply every lobby rule to world " + world.getName()
                    + "; the menu is unaffected", e);
        }
    }

    void applyRules(World world) {
        world.setDifficulty(difficulty);
        // The nether and the end have no time of day and refuse setTime.
        if (settings.flag("freezeTime", true) && !world.isFixedTime()) {
            world.setTime(Math.floorMod(settings.number("time", NOON), 24000L));
        }
        if (settings.flag("clearWeather", true)) {
            world.setStorm(false);
            world.setThundering(false);
        }
        world.setGameRule(GameRules.PVP, settings.flag("pvp", false));
        world.setGameRule(GameRules.SPAWN_MOBS, settings.flag("spawnMobs", false));
        world.setGameRule(GameRules.SPAWN_WANDERING_TRADERS, settings.flag("spawnMobs", false));
        world.setGameRule(GameRules.MOB_GRIEFING, settings.flag("mobGriefing", false));
        world.setGameRule(GameRules.TNT_EXPLODES, settings.flag("tntExplodes", false));
        world.setGameRule(GameRules.KEEP_INVENTORY, settings.flag("keepInventory", true));
        world.setGameRule(GameRules.IMMEDIATE_RESPAWN, settings.flag("immediateRespawn", true));
        world.setGameRule(GameRules.SHOW_ADVANCEMENT_MESSAGES, settings.flag("showAdvancementMessages", false));
        world.setGameRule(GameRules.ADVANCE_TIME, !settings.flag("freezeTime", true));
        world.setGameRule(GameRules.ADVANCE_WEATHER, !settings.flag("clearWeather", true));
    }

    @EventHandler
    public void onWorldLoad(WorldLoadEvent event) {
        protect(event.getWorld());
    }

    @EventHandler
    public void onJoin(PlayerJoinEvent event) {
        Player player = event.getPlayer();
        if (settings.flag("disableHunger", true)) {
            player.setFoodLevel(20);
        }
        if (!player.hasPermission(BUILD_PERMISSION)) {
            player.setGameMode(gameMode);
            if (settings.flag("teleportOnJoin", true)) {
                player.teleport(player.getWorld().getSpawnLocation());
            }
        } else if (gameMode == player.getGameMode()
                && (gameMode == GameMode.ADVENTURE || gameMode == GameMode.SPECTATOR)) {
            // Minecraft restores the mode this lobby gave the player before the permission was granted.
            player.setGameMode(GameMode.CREATIVE);
        }
        if (settings.flag("showWelcome", true)) {
            player.sendMessage(hint(FelisPaperPlugin.zh(player)));
        }
        if (settings.flag("openMenuOnJoin", false) && player.getListeningPluginChannels().contains(Control.CHANNEL)) {
            player.performCommand("menu");
        }
    }

    /** The proxy registers its channel after the join, and Paper drops what is sent to it before that. */
    @EventHandler
    public void onChannel(PlayerRegisterChannelEvent event) {
        if (settings.flag("openMenuOnJoin", false) && Control.CHANNEL.equals(event.getChannel())) {
            event.getPlayer().performCommand("menu");
        }
    }

    Component hint(boolean zh) {
        Component open = Component.text(zh ? "[打开服务器菜单]" : "[Open the server menu]",
                        NamedTextColor.GREEN, TextDecoration.BOLD)
                .clickEvent(ClickEvent.runCommand("/menu"))
                .hoverEvent(HoverEvent.showText(Component.text(zh ? "点击运行 /menu" : "Click to run /menu")));
        return Component.text(settings.text(zh ? "welcomeZh" : "welcomeEn",
                        zh ? "欢迎来到大厅。输入 /menu 或点击 " : "Welcome to the lobby. Type /menu or click "),
                        NamedTextColor.GOLD)
                .append(open)
                .append(Component.text(zh ? "，选一个服务器进入。" : " to pick a server to join.",
                        NamedTextColor.GOLD));
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onDamage(EntityDamageEvent event) {
        if (!(event.getEntity() instanceof Player player)) {
            return;
        }
        if (settings.flag("invulnerable", true)) {
            event.setCancelled(true);
        }
        if (settings.flag("voidRescue", true) && event.getCause() == EntityDamageEvent.DamageCause.VOID) {
            player.teleport(player.getWorld().getSpawnLocation());
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onHunger(FoodLevelChangeEvent event) {
        if (settings.flag("disableHunger", true) && event.getEntity() instanceof Player) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onBreak(BlockBreakEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onPlace(BlockPlaceEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onPour(PlayerBucketEmptyEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onScoop(PlayerBucketFillEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onInteract(PlayerInteractEvent event) {
        if (!guarded(event.getPlayer())) {
            return;
        }
        Block block = event.getClickedBlock();
        if (event.getMaterial().name().endsWith("_SPAWN_EGG")
                || block != null && changes(event.getAction(), block.getType())) {
            event.setCancelled(true);
        }
    }

    /** Stepping destroys farmland and turtle eggs, and a click empties or moves the other blocks listed here. */
    private static boolean changes(Action action, Material type) {
        if (action == Action.PHYSICAL) {
            return type == Material.FARMLAND || type == Material.TURTLE_EGG;
        }
        return switch (type) {
            case CHISELED_BOOKSHELF, DECORATED_POT, JUKEBOX, DRAGON_EGG -> true;
            default -> type.name().endsWith("_SHELF");
        };
    }

    /** Right-clicking a flower pot takes or places its plant. */
    @EventHandler(priority = EventPriority.LOW)
    public void onFlowerPot(PlayerFlowerPotManipulateEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    /** Only the editor stays closed: a sign that runs a command keeps working. */
    @EventHandler(priority = EventPriority.LOW)
    public void onSign(PlayerOpenSignEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onLectern(PlayerTakeLecternBookEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    /** Raised for paintings and item frames. */
    @EventHandler(priority = EventPriority.LOW)
    public void onHangingPlace(HangingPlaceEvent event) {
        if (guardedCulprit(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    /** Raised for armor stands, boats, minecarts and end crystals. */
    @EventHandler(priority = EventPriority.LOW)
    public void onEntityPlace(EntityPlaceEvent event) {
        if (guardedCulprit(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    /** Fire spreads with nobody behind it, so only a builder may start one. */
    @EventHandler(priority = EventPriority.LOW)
    public void onIgnite(BlockIgniteEvent event) {
        if (settings.flag("protectBuild", true) &&
                (!(event.getIgnitingEntity() instanceof Player player) || guarded(player))) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onBurn(BlockBurnEvent event) {
        if (settings.flag("protectBuild", true)) {
            event.setCancelled(true);
        }
    }

    /** Protects mobs and objects; between players, "pvp" and "invulnerable" decide. */
    @EventHandler(priority = EventPriority.LOW)
    public void onHit(EntityDamageByEntityEvent event) {
        if (!(event.getEntity() instanceof Player) && guardedCulprit(event.getDamager())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onHangingBreak(HangingBreakByEntityEvent event) {
        if (guardedCulprit(event.getRemover())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onVehicleDestroy(VehicleDestroyEvent event) {
        if (guardedCulprit(event.getAttacker())) {
            event.setCancelled(true);
        }
    }

    /** Right-clicking an item frame takes or turns what it holds. */
    @EventHandler(priority = EventPriority.LOW)
    public void onFrame(PlayerInteractEntityEvent event) {
        if (event.getRightClicked() instanceof ItemFrame && guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.LOW)
    public void onArmorStand(PlayerArmorStandManipulateEvent event) {
        if (guarded(event.getPlayer())) {
            event.setCancelled(true);
        }
    }

    /** True when the entity is a guarded player, or a projectile one of them shot. */
    private boolean guardedCulprit(Entity culprit) {
        if (culprit instanceof Projectile projectile && projectile.getShooter() instanceof Player shooter) {
            return guarded(shooter);
        }
        return culprit instanceof Player player && guarded(player);
    }
}
