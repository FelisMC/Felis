package best.lolicon.felis.velocity;

import best.lolicon.felis.link.LinkConfig;
import best.lolicon.felis.link.LinkConfigLoader;

import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Locale;
import java.util.Properties;
import java.util.function.Consumer;

// Keep login and lobby distinct; a proxy without a root-domain routes joins only when its mode asks for it.
final class FelisVelocityConfig {
    static final String ENV_ROOT_DOMAIN = "FELIS_ROOT_DOMAIN";
    static final String ENV_LOGIN = "FELIS_LOGIN_SERVER";
    static final String ENV_LOBBY = "FELIS_LOBBY_SERVER";
    static final String ENV_PANEL_HOSTNAME = "FELIS_PANEL_HOSTNAME";
    static final String ENV_ADMIN_HOSTNAME = "FELIS_ADMIN_HOSTNAME";
    static final String ENV_PANEL_PORT = "FELIS_PANEL_PORT";
    static final String ENV_MODE = "FELIS_PROXY_MODE";
    static final String ENV_TUNNEL_PORT = "FELIS_TUNNEL_PORT"; // set by the platform's proxy image only
    private static final String KEY_ROOT_DOMAIN = "root-domain";
    private static final String KEY_LOGIN = "login-server";
    private static final String KEY_LOBBY = "lobby-server";
    private static final String KEY_PANEL_HOSTNAME = "panel-hostname";
    private static final String KEY_ADMIN_HOSTNAME = "admin-hostname";
    private static final String KEY_PANEL_PORT = "panel-port";
    private static final String KEY_MODE = "mode";
    static final String MODE_NANO = "nano";
    static final String MODE_ROUTING = "routing"; // set by the platform's proxy image
    private static final String DEFAULT_LOGIN = "login";
    private static final String DEFAULT_LOBBY = "lobby";

    private final Path file;
    private final LinkConfig linkConfig;
    private final String rootDomain;  // null → no subdomain routing
    private final String loginServer;
    private final String lobbyServer;
    private final String panelHostname;  // null → fall back to console.<root>
    private final String adminHostname;  // null → fall back to op.console.<root>
    private final String mode;  // null → routing follows the root-domain

    private FelisVelocityConfig(Path file, LinkConfig linkConfig, String rootDomain,
                                String loginServer, String lobbyServer,
                                String panelHostname, String adminHostname, String mode) {
        this.file = file;
        this.linkConfig = linkConfig;
        this.rootDomain = rootDomain;
        this.loginServer = loginServer;
        this.lobbyServer = lobbyServer;
        this.panelHostname = panelHostname;
        this.adminHostname = adminHostname;
        this.mode = mode;
    }

    // load reads the file; notice hears of a service token replaced in it later.
    static FelisVelocityConfig load(Path file, Consumer<String> notice) throws IOException {
        LinkConfig link = LinkConfigLoader.load(file, notice); // url + token (required) + template + validate
        Properties props = new Properties();
        if (Files.exists(file)) {
            try (InputStream in = Files.newInputStream(file)) {
                props.load(in);
            }
        }
        String root = trimToNull(firstNonBlank(System.getenv(ENV_ROOT_DOMAIN), props.getProperty(KEY_ROOT_DOMAIN)));
        String login = trimToNull(firstNonBlank(System.getenv(ENV_LOGIN), props.getProperty(KEY_LOGIN)));
        String lobby = lobbyName(System.getenv(ENV_LOBBY), props.getProperty(KEY_LOBBY));
        String panel = trimToNull(firstNonBlank(System.getenv(ENV_PANEL_HOSTNAME), props.getProperty(KEY_PANEL_HOSTNAME)));
        String admin = trimToNull(firstNonBlank(System.getenv(ENV_ADMIN_HOSTNAME), props.getProperty(KEY_ADMIN_HOSTNAME)));
        String mode = proxyMode(firstNonBlank(System.getenv(ENV_MODE), props.getProperty(KEY_MODE)));
        login = login == null ? DEFAULT_LOGIN : login;
        if (login.equalsIgnoreCase(lobby)) {
            throw new IOException("login-server and lobby-server must be different");
        }
        return new FelisVelocityConfig(
                file, link, root == null ? null : root.toLowerCase(Locale.ROOT), login, lobby,
                panel == null ? null : panel.toLowerCase(Locale.ROOT),
                admin == null ? null : admin.toLowerCase(Locale.ROOT), mode);
    }

    LinkConfig linkConfig() {
        return linkConfig;
    }

    /** rootDomain is the deployment zone, or null on an install reached by its address, where no host routes to a server. */
    String rootDomain() {
        return rootDomain;
    }

    /** loginServer is where a fresh connection waits until its account link is confirmed. */
    String loginServer() {
        return loginServer;
    }

    /** lobbyServer is the post-auth server name waiters are parked in; empty on an install without a lobby. */
    String lobbyServer() {
        return lobbyServer;
    }

    // panelHostname falls back to console.<root-domain>, and is null when neither is configured.
    String panelHostname() {
        if (panelHostname != null) {
            return panelHostname;
        }
        return rootDomain == null ? null : "console." + rootDomain;
    }

    // adminHostname falls back to op.console.<root-domain>, and is null when neither is configured.
    String adminHostname() {
        if (adminHostname != null) {
            return adminHostname;
        }
        return rootDomain == null ? null : "op.console." + rootDomain;
    }

    /** panelUrl is the player web panel's address with the panel port, or null when no host is configured. */
    String panelUrl() {
        return webUrl(panelHostname(), panelPort());
    }

    /** adminUrl is the operator console's address with the panel port, or null when no host is configured. */
    String adminUrl() {
        return webUrl(adminHostname(), panelPort());
    }

    // panelPort is read on every call, so a changed access method reaches the proxy without a restart.
    private String panelPort() {
        String env = System.getenv(ENV_PANEL_PORT);
        if (env != null && !env.trim().isEmpty()) {
            return env;
        }
        Properties props = new Properties();
        try (InputStream in = Files.newInputStream(file)) {
            props.load(in);
        } catch (IOException | IllegalArgumentException e) {
            return null;
        }
        return props.getProperty(KEY_PANEL_PORT);
    }

    // webUrl leaves out a port that is missing, invalid or 443.
    static String webUrl(String host, String rawPort) {
        if (host == null) {
            return null;
        }
        String port = trimToNull(rawPort);
        if (port != null) {
            try {
                int p = Integer.parseInt(port);
                if (p > 0 && p < 65536 && p != 443) {
                    return "https://" + host + ":" + p;
                }
            } catch (NumberFormatException ignored) {
                // no port
            }
        }
        return "https://" + host;
    }

    /** nano is true on a Felis-nano network. */
    boolean nano() {
        return MODE_NANO.equals(mode);
    }

    /** signInOnly is true when the proxy keeps its own servers and routing and Felis handles only sign-in. */
    boolean signInOnly() {
        return nano() || (mode == null && rootDomain == null);
    }

    private static String proxyMode(String raw) throws IOException {
        String mode = trimToNull(raw);
        if (mode == null) {
            return null;
        }
        String known = mode.toLowerCase(Locale.ROOT);
        if (known.equals(MODE_NANO) || known.equals(MODE_ROUTING)) {
            return known;
        }
        throw new IOException("mode must be \"" + MODE_NANO + "\", \"" + MODE_ROUTING
                + "\" or left out (got \"" + mode + "\")");
    }

    // lobbyName prefers the environment; a name set but left blank means the install has no lobby, an unset one the default.
    static String lobbyName(String env, String property) {
        String raw = env != null ? env : property;
        if (raw == null) {
            return DEFAULT_LOBBY;
        }
        return raw.trim();
    }

    private static String firstNonBlank(String a, String b) {
        if (a != null && !a.trim().isEmpty()) {
            return a;
        }
        return b;
    }

    private static String trimToNull(String s) {
        if (s == null) {
            return null;
        }
        String t = s.trim();
        return t.isEmpty() ? null : t;
    }
}
