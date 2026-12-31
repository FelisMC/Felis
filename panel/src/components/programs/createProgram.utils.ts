import { computeResourceState, identityIssue } from "@/components/create-server/createServer.utils";
import { gibQuantity } from "@/components/gib.utils";
import type { CreateProgramRequest, ExecutionNode, FrpSettingsRequest, ProgramKind } from "@/lib/types";
import { DEFAULT_FRP_PORT, DEFAULT_GAME_PORT, frpHostValid, frpRequest, parsePort } from "./frp.utils";
import { runReady, type RunChoice } from "./program.utils";

export interface FrpServerForm {
  serverAddr: string;
  serverPort: string;
  token: string;
  /** Leads a port of the frp server to the game entry. */
  publishGame: boolean;
  gamePort: string;
}

export interface CreateProgramForm {
  kind: ProgramKind;
  /** Empty until the display name gives one or it is typed; the server then assigns it. */
  name: string;
  displayName: string;
  nodeName: string;
  run: RunChoice;
  frp: FrpServerForm;
  /** null until the person changes the value suggested for the kind. */
  memory: string | null;
  storage: string | null;
  cpu: string | null;
}

export const SUGGESTED_SIZE: Record<ProgramKind, { memory: string; storage: string }> = {
  frpc: { memory: "128 MiB", storage: "1" },
  jar: { memory: "512 MiB", storage: "5" },
  image: { memory: "256 MiB", storage: "5" },
};

export function newProgramForm(): CreateProgramForm {
  return {
    kind: "frpc",
    name: "",
    displayName: "",
    nodeName: "",
    run: { java: 21, jar: "", image: "", command: [] },
    frp: { serverAddr: "", serverPort: DEFAULT_FRP_PORT, token: "", publishGame: false, gamePort: DEFAULT_GAME_PORT },
    memory: null,
    storage: null,
    cpu: null,
  };
}

type Resources = ReturnType<typeof computeResourceState>;

function frpReady(frp: FrpServerForm): boolean {
  return (
    frpHostValid(frp.serverAddr.trim()) &&
    parsePort(frp.serverPort) !== null &&
    (!frp.publishGame || parsePort(frp.gamePort) !== null)
  );
}

/** createProgramBlocker names the first thing the form still needs, in the order the fields appear. */
export function createProgramBlocker(form: CreateProgramForm, resources: Resources, workers: ExecutionNode[] | null): string | null {
  if (!form.name && !form.displayName.trim()) return "servers:create_blocker_name";
  if (identityIssue(form.name)) return "servers:create_blocker_identity";
  if (form.kind === "frpc" ? !frpReady(form.frp) : !runReady(form.kind, form.run)) return `programs:blocker_${form.kind}`;
  if (workers && !workers.some((node) => node.name === form.nodeName)) return "servers:create_blocker_node";
  if (resources.memoryIssue || resources.storageIssue || resources.cpu?.issue) return "servers:create_blocker_resources";
  return null;
}

/** missingForStart names what the program still needs before a first start is of any use. */
export function missingForStart(form: CreateProgramForm, jarFile: File | null): string | null {
  if (form.kind === "jar" && !jarFile) return "servers:create_server_start_needs_jar";
  if (form.kind === "frpc" && !form.frp.publishGame) return "programs:start_needs_tunnels";
  return null;
}

function runFields(form: CreateProgramForm): Pick<CreateProgramRequest, "java" | "jar" | "image" | "command"> {
  switch (form.kind) {
    case "frpc":
      return {};
    case "jar":
      return { java: form.run.java, jar: form.run.jar.trim() };
    case "image":
      return { image: form.run.image.trim(), command: form.run.command };
  }
}

export function createProgramRequest(form: CreateProgramForm, resources: Resources, distributed: boolean): CreateProgramRequest {
  const displayName = form.displayName.trim();
  return {
    name: form.name,
    ...(displayName && displayName !== form.name && { displayName }),
    kind: form.kind,
    ...runFields(form),
    memory: gibQuantity(resources.memoryGiB!),
    storage: gibQuantity(resources.storageGiB!),
    ...(resources.cpu?.milli && { cpu: `${resources.cpu.milli}m` }),
    ...(distributed && { nodeName: form.nodeName }),
  };
}

/** firstFrpSettings is the new client's configuration, with a tunnel to the game entry when one was asked for. */
export function firstFrpSettings(program: string, frp: FrpServerForm, revision: string): FrpSettingsRequest {
  const game = {
    id: "game",
    name: `${program}-minecraft`,
    protocol: "tcp",
    target: "game",
    server: "",
    address: "",
    port: "",
    remotePort: frp.gamePort,
  } as const;
  return frpRequest(
    { serverAddr: frp.serverAddr, serverPort: frp.serverPort, user: "", token: frp.token, tunnels: frp.publishGame ? [game] : [] },
    revision,
  );
}
