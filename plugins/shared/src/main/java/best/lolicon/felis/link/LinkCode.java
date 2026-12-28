package best.lolicon.felis.link;

import java.net.URI;

/** A one-time link code and the page that redeems it, which is null when no panel address is configured. */
public record LinkCode(String code, String panelUrl) {

    /** Only a directly accessed panel has a port in its address, and its certificate is self-signed by default. */
    public static boolean certificateMayWarn(String panelUrl) {
        return URI.create(panelUrl).getPort() != -1;
    }
}
