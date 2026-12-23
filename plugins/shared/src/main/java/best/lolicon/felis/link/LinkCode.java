package best.lolicon.felis.link;

/** A one-time link code and the page that redeems it, which is null when no panel address is configured. */
public record LinkCode(String code, String panelUrl) {
}
