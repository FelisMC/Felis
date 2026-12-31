import { computeResourceState, identityIssue } from "@/components/create-server/createServer.utils";
import { gibQuantity } from "@/components/gib.utils";
import { extraPortsValid, type ExtraPortDraft } from "@/components/server-config/config.utils";
import type { CreateProgramRequest, ExecutionNode, StartupEnvVar } from "@/lib/types";
import { EMPTY_RUN, runIssue, runRequest, runsFrpClient, type RunChoice } from "./program.utils";

export interface CreateProgramForm {
  /** Empty until the display name gives one or it is typed; the server then assigns it. */
  name: string;
  displayName: string;
  nodeName: string;
  run: RunChoice;
  env: StartupEnvVar[];
  ports: ExtraPortDraft[];
  memory: string;
  storage: string;
  cpu: string | null;
}

export const NEW_PROGRAM: CreateProgramForm = {
  name: "",
  displayName: "",
  nodeName: "",
  run: EMPTY_RUN,
  env: [],
  ports: [],
  memory: "512 MiB",
  storage: "5",
  cpu: null,
};

const FRP_CONFIG = "frpc.toml";
const PRESET_JAR = "app.jar";

/** The presets fill in the form; every field stays editable. */
export const PRESETS = {
  frp: {
    run: { ...EMPTY_RUN, image: "docker.io/fatedier/frpc:v0.73.0", commandLine: `frpc -c ${FRP_CONFIG}` },
    memory: "128 MiB",
    storage: "1",
  },
  java: {
    run: {
      ...EMPTY_RUN,
      image: "docker.io/library/eclipse-temurin:21-jre",
      commandLine: `java -XX:MaxRAMPercentage=75 -XX:+ExitOnOutOfMemoryError -jar ${PRESET_JAR}`,
    },
    memory: "512 MiB",
    storage: "5",
  },
} satisfies Record<string, Pick<CreateProgramForm, "run" | "memory" | "storage">>;

export type Preset = keyof typeof PRESETS;

const usesPresetJar = (run: RunChoice) => run.commandLine === PRESETS.java.run.commandLine;

/** withChosenJar puts the name of the only chosen jar into the command of the Java preset. */
export function withChosenJar(run: RunChoice, files: readonly File[]): RunChoice {
  const jars = files.filter((file) => file.name.toLowerCase().endsWith(".jar"));
  if (!usesPresetJar(run) || jars.length !== 1) return run;
  const [{ name }] = jars;
  const word = /^[\w.+][\w.+-]*$/.test(name) ? name : `'./${name.replaceAll("'", `'\\''`)}'`;
  return { ...run, commandLine: run.commandLine.replace(PRESET_JAR, () => word) };
}

type Resources = ReturnType<typeof computeResourceState>;

const portsOf = (ports: ExtraPortDraft[]) => ports.map(({ protocol, port }) => ({ protocol, port: Number(port) }));

function envValid(env: StartupEnvVar[]): boolean {
  const names = new Set(env.map(({ name }) => name));
  return names.size === env.length && env.every(({ name }) => /^[a-z_][a-z0-9_.-]{0,127}$/i.test(name));
}

/** createProgramBlocker names the first thing the form still needs, in the order the fields appear. */
export function createProgramBlocker(form: CreateProgramForm, resources: Resources, workers: ExecutionNode[] | null): string | null {
  if (!form.name && !form.displayName.trim()) return "servers:create_blocker_name";
  if (identityIssue(form.name)) return "servers:create_blocker_identity";
  const issue = runIssue(form.run);
  if (issue) return `issue_${issue}`;
  if (!envValid(form.env)) return "issue_env";
  if (!extraPortsValid(portsOf(form.ports), true)) return "servers:edit_blocker_ports";
  if (workers && !workers.some((node) => node.name === form.nodeName)) return "servers:create_blocker_node";
  if (resources.memoryIssue || resources.storageIssue || resources.cpu?.issue) return "servers:create_blocker_resources";
  return null;
}

/** startNeeds names what the first start of a filled-in preset still lacks. */
export function startNeeds({ run }: CreateProgramForm, files: readonly File[]): "tunnels" | "files" | null {
  if (usesPresetJar(run) && files.length === 0) return "files";
  const readsFrpConfig = runsFrpClient(run.image, run.commandLine) && run.commandLine.includes(FRP_CONFIG);
  return readsFrpConfig && !files.some((file) => file.name === FRP_CONFIG) ? "tunnels" : null;
}

export function createProgramRequest(form: CreateProgramForm, resources: Resources, distributed: boolean): CreateProgramRequest {
  const displayName = form.displayName.trim();
  return {
    name: form.name,
    ...(displayName && displayName !== form.name && { displayName }),
    ...runRequest(form.run),
    env: form.env,
    extraPorts: portsOf(form.ports),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    ...(resources.cpu?.milli && { cpu: `${resources.cpu.milli}m` }),
    ...(distributed && { nodeName: form.nodeName }),
  };
}
