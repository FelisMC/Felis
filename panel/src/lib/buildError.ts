export type BuildErrorCause = "scan" | "deadline" | "memory" | "stopped" | "fetch" | "dockerfile" | "push";

const FRAGMENTS: [fragment: string, cause: BuildErrorCause][] = [
  ["the scan blocked the image", "scan"],
  ["the build ran past its", "deadline"],
  ["ran out of memory (build_mem_limit", "memory"],
  ["the node stopped the build pod", "stopped"],
  ["fetching the build context failed", "fetch"],
  ["the image build failed", "dockerfile"],
  ["the registry push failed", "push"],
];

/** buildErrorCause names the known cause in a build's recorded error, or undefined for any other error. */
export function buildErrorCause(error: string): BuildErrorCause | undefined {
  return FRAGMENTS.find(([fragment]) => error.includes(fragment))?.[1];
}

export function buildFailureDocsUrl(language: string): string {
  return `https://docs.felismc.com${language.startsWith("zh") ? "" : "/en"}/operations/troubleshooting#build-failures`;
}
