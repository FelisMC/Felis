import { createHash } from "node:crypto";
import type {
  CreateProgramRequest,
  FrpSettings,
  FrpSettingsRequest,
  FrpTunnel,
  ProgramPatch,
  ProgramReach,
  ProgramSpec,
  ServerStatus,
} from "../src/lib/types";

const RUNTIMES = [8, 17, 21, 25];
const FRPC_IMAGE = `registry.felis.svc:5000/mirror/frpc:v0.73.0@sha256:${"4f".repeat(32)}`;
const PINNED = `sha256:${"9c".repeat(32)}`;

export interface MockProgram {
  program: ProgramSpec;
  image: string;
}

export type ProgramRefusal = "bad_program" | "bad_frp" | "program_staff_only" | "reach_staff_only" | "reach_foreign_server";

function revisionOf(settings: Omit<FrpSettings, "revision">): string {
  return createHash("sha256").update(JSON.stringify(settings)).digest("hex");
}

export function emptyFrp(): FrpSettings {
  return { serverAddr: "", serverPort: 0, user: "", tokenSet: false, tunnels: [], otherProxies: [], revision: "" };
}

export function seedFrp(): FrpSettings {
  const settings = {
    serverAddr: "frp.example.com",
    serverPort: 7000,
    user: "",
    tokenSet: true,
    tunnels: [
      { name: "frp-minecraft", protocol: "tcp", gameEntry: true, remotePort: 25565 },
      { name: "voice", protocol: "udp", server: "survival", port: 24454, remotePort: 24454 },
    ] satisfies FrpTunnel[],
    otherProxies: ["status-page"],
  };
  return { ...settings, revision: revisionOf(settings) };
}

/** seedPrograms gives one program of each kind; the jar belongs to an ordinary user. */
export function seedPrograms(): (Partial<ServerStatus> & MockProgram & { name: string; displayName: string; owner: string | null; phase: "Running" | "Stopped" })[] {
  return [
    {
      name: "frp",
      displayName: "公网隧道",
      owner: null,
      phase: "Running",
      program: { kind: "frpc", reach: { gameEntry: true, servers: ["survival"] } },
      image: FRPC_IMAGE,
      memory: "128Mi",
      storageSize: "1Gi",
      tags: ["网络"],
    },
    {
      name: "chat-bridge",
      displayName: "群聊转发",
      owner: "linked",
      phase: "Running",
      program: { kind: "jar", java: 21, jar: "bridge.jar", reach: { servers: ["skyblock-02"] } },
      image: `registry.felis.svc:5000/mirror/server-runtime:java21@${PINNED}`,
      memory: "512Mi",
      storageSize: "5Gi",
    },
    {
      name: "status-page",
      displayName: "状态页",
      owner: null,
      phase: "Stopped",
      program: { kind: "image", command: ["node", "server/server.js"], reach: { cidrs: ["192.168.1.20/32"] } },
      image: `docker.io/louislam/uptime-kuma:2@${PINNED}`,
      memory: "256Mi",
      storageSize: "5Gi",
    },
  ];
}

function runImage(program: ProgramSpec, image: string): string {
  switch (program.kind) {
    case "frpc":
      return FRPC_IMAGE;
    case "jar":
      return `registry.felis.svc:5000/mirror/server-runtime:java${program.java}@${PINNED}`;
    case "image":
      return image.includes("@") ? image : `${image}@${PINNED}`;
  }
}

function valid(program: ProgramSpec, image: string): boolean {
  if (program.kind === "jar") return RUNTIMES.includes(program.java ?? 0) && !!program.jar?.endsWith(".jar");
  return program.kind === "frpc" || (program.kind === "image" && image.trim() !== "");
}

/** reachRefusal applies the rule that only the staff opens the game entry and private networks. */
function reachRefusal(want: ProgramReach, granted: ProgramReach, staff: boolean, manages: (server: string) => boolean): ProgramRefusal | null {
  if (want.servers?.some((s) => !granted.servers?.includes(s) && !manages(s))) return "reach_foreign_server";
  if (staff) return null;
  const opensNetwork = want.cidrs?.some((cidr) => !granted.cidrs?.includes(cidr));
  return (want.gameEntry && !granted.gameEntry) || opensNetwork ? "reach_staff_only" : null;
}

export function newProgram(req: CreateProgramRequest, staff: boolean, manages: (server: string) => boolean): MockProgram | ProgramRefusal {
  if (req.kind === "image" && !staff) return "program_staff_only";
  const program: ProgramSpec = { kind: req.kind, java: req.java, jar: req.jar, command: req.command, reach: req.reach ?? {} };
  if (!valid(program, req.image ?? "")) return "bad_program";
  return reachRefusal(program.reach ?? {}, {}, staff, manages) ?? { program, image: runImage(program, req.image ?? "") };
}

export function patchedProgram(current: MockProgram, patch: ProgramPatch, staff: boolean, manages: (server: string) => boolean): MockProgram | ProgramRefusal {
  const { image: wanted, ...fields } = patch;
  if ((wanted !== undefined || fields.command) && !staff) return "program_staff_only";
  const program = { ...current.program, ...fields };
  const image = wanted ?? current.image;
  if (!valid(program, image)) return "bad_program";
  return reachRefusal(program.reach ?? {}, current.program.reach ?? {}, staff, manages) ?? { program, image: runImage(program, image) };
}

/** savedFrp returns the stored settings and what the program may reach for them. */
export function savedFrp(
  current: FrpSettings,
  req: FrpSettingsRequest,
  granted: ProgramReach,
  staff: boolean,
  manages: (server: string) => boolean,
): { settings: FrpSettings; reach: ProgramReach } | ProgramRefusal {
  if (!req.serverAddr || !req.serverPort) return "bad_frp";
  const servers = [...new Set(req.tunnels.flatMap((t) => (t.server ? [t.server] : [])))].sort();
  const cidrs = [...new Set(req.tunnels.flatMap((t) => (t.address ? [`${t.address}/32`] : [])))].sort();
  const reach: ProgramReach = {
    gameEntry: req.tunnels.some((t) => t.gameEntry) || (!staff && granted.gameEntry),
    servers,
    cidrs: staff ? cidrs : [...new Set([...cidrs, ...(granted.cidrs ?? [])])],
  };
  const refused = reachRefusal(reach, granted, staff, manages);
  if (refused) return refused;
  const settings = {
    serverAddr: req.serverAddr,
    serverPort: req.serverPort,
    user: req.user ?? "",
    tokenSet: req.token === undefined ? current.tokenSet : req.token !== "",
    tunnels: req.tunnels,
    otherProxies: current.otherProxies,
  };
  return { settings: { ...settings, revision: revisionOf(settings) }, reach };
}
