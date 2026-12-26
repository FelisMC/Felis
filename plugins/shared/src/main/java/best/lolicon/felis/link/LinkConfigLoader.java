package best.lolicon.felis.link;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Properties;
import java.util.function.Consumer;
import java.util.function.LongSupplier;
import java.util.function.UnaryOperator;

// Environment overrides properties; absent values create a template and fail, while an invalid address or timeout is rejected.
public final class LinkConfigLoader {
    public static final String ENV_URL = "FELIS_API_BASE_URL";
    public static final String ENV_TOKEN = "FELIS_SERVICE_TOKEN";
    private static final String KEY_URL = "api-base-url";
    public static final String ENV_CONNECT_TIMEOUT = "FELIS_API_CONNECT_TIMEOUT_SECONDS";
    public static final String ENV_REQUEST_TIMEOUT = "FELIS_API_REQUEST_TIMEOUT_SECONDS";
    static final int DEFAULT_TIMEOUT_SECONDS = 10;
    static final int MAX_TIMEOUT_SECONDS = 120;
    private static final String KEY_TOKEN = "service-token";
    private static final String KEY_CONNECT_TIMEOUT = "connect-timeout-seconds";
    private static final String KEY_REQUEST_TIMEOUT = "request-timeout-seconds";

    private LinkConfigLoader() {
    }

    // Create a template when absent but reject missing required values and an invalid address or timeout.
    public static LinkConfig load(Path propertiesFile) throws IOException {
        return load(propertiesFile, msg -> { });
    }

    /** notice is told when a token read from the file is replaced; one from the environment never changes. */
    public static LinkConfig load(Path propertiesFile, Consumer<String> notice) throws IOException {
        return load(propertiesFile, System::getenv, notice, System::nanoTime);
    }

    static LinkConfig load(Path propertiesFile, UnaryOperator<String> env) throws IOException {
        return load(propertiesFile, env, msg -> { }, System::nanoTime);
    }

    static LinkConfig load(Path propertiesFile, UnaryOperator<String> env, Consumer<String> notice,
                           LongSupplier clock) throws IOException {
        Properties props = new Properties();
        if (Files.exists(propertiesFile)) {
            try (InputStream in = Files.newInputStream(propertiesFile)) {
                props.load(in);
            }
        } else {
            writeTemplate(propertiesFile);
        }

        String url = firstNonBlank(env.apply(ENV_URL), props.getProperty(KEY_URL));
        String token = firstNonBlank(env.apply(ENV_TOKEN), props.getProperty(KEY_TOKEN));

        if (isBlank(url) || isBlank(token)) {
            throw new IOException("set " + ENV_URL + "/" + ENV_TOKEN
                    + " or fill in " + propertiesFile + " (" + KEY_URL + ", " + KEY_TOKEN + ")");
        }
        if (!isHttpAddress(url.trim())) {
            throw new IOException(KEY_URL + " (" + ENV_URL + ") must be an address such as http://10.43.0.10:8081, got \""
                    + url.trim() + "\"");
        }
        Duration connect = seconds(KEY_CONNECT_TIMEOUT, ENV_CONNECT_TIMEOUT,
                firstNonBlank(env.apply(ENV_CONNECT_TIMEOUT), props.getProperty(KEY_CONNECT_TIMEOUT)));
        Duration request = seconds(KEY_REQUEST_TIMEOUT, ENV_REQUEST_TIMEOUT,
                firstNonBlank(env.apply(ENV_REQUEST_TIMEOUT), props.getProperty(KEY_REQUEST_TIMEOUT)));
        if (isBlank(env.apply(ENV_TOKEN))) {
            return new LinkConfig(url, new FileToken(propertiesFile, KEY_TOKEN, token, clock, notice), connect, request);
        }
        return new LinkConfig(url, token, connect, request);
    }

    private static boolean isHttpAddress(String url) {
        try {
            URI uri = new URI(url);
            return uri.getHost() != null
                    && ("http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme()));
        } catch (URISyntaxException e) {
            return false;
        }
    }

    private static Duration seconds(String key, String envName, String raw) throws IOException {
        if (isBlank(raw)) {
            return Duration.ofSeconds(DEFAULT_TIMEOUT_SECONDS);
        }
        String v = raw.trim();
        int n;
        try {
            n = Integer.parseInt(v);
        } catch (NumberFormatException e) {
            n = 0;
        }
        if (n < 1 || n > MAX_TIMEOUT_SECONDS) {
            throw new IOException(key + " (" + envName + ") must be a whole number of seconds from 1 to "
                    + MAX_TIMEOUT_SECONDS + ", got \"" + v + "\"");
        }
        return Duration.ofSeconds(n);
    }

    private static void writeTemplate(Path file) throws IOException {
        Path parent = file.getParent();
        if (parent != null) {
            Files.createDirectories(parent);
        }
        String template =
                "# Felis link configuration.\n"
                + "# Both values are normally injected via environment variables\n"
                + "# (" + ENV_URL + ", " + ENV_TOKEN + "); this file is the fallback.\n"
                + "#\n"
                + "# " + KEY_URL + ": base URL of the felis-api internal face: the ClusterIP\n"
                + "# of Service felis-api-internal, port 8081, e.g. http://10.43.0.10:8081\n"
                + "# (kubectl -n felis get svc felis-api-internal). The installer writes it for\n"
                + "# the proxy; it is reachable from the k3s node and permitted pods only.\n"
                + KEY_URL + "=\n"
                + "#\n"
                + "# " + KEY_TOKEN + ": the internal service token (keep this secret).\n"
                + KEY_TOKEN + "=\n"
                + "#\n"
                + "# Optional call timeouts in whole seconds (1-" + MAX_TIMEOUT_SECONDS + ", default "
                + DEFAULT_TIMEOUT_SECONDS + "): " + KEY_CONNECT_TIMEOUT + " bounds opening the\n"
                + "# connection, " + KEY_REQUEST_TIMEOUT + " the whole call once it is open\n"
                + "# (" + ENV_CONNECT_TIMEOUT + ", " + ENV_REQUEST_TIMEOUT + ").\n"
                + "#" + KEY_CONNECT_TIMEOUT + "=" + DEFAULT_TIMEOUT_SECONDS + "\n"
                + "#" + KEY_REQUEST_TIMEOUT + "=" + DEFAULT_TIMEOUT_SECONDS + "\n";
        try (OutputStream out = Files.newOutputStream(file)) {
            out.write(template.getBytes(StandardCharsets.UTF_8));
        }
    }

    private static String firstNonBlank(String a, String b) {
        return !isBlank(a) ? a : b;
    }

    private static boolean isBlank(String s) {
        return s == null || s.trim().isEmpty();
    }
}
