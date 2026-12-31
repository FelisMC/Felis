import { createHash } from "node:crypto";
import type {
  CreateProgramRequest,
  FrpSettings,
  FrpSettingsRequest,
  FrpTunnel,
  ProgramPatch,
  ProgramSpec,
  ServerStatus,
} from "../src/lib/types";

const PINNED = `sha256:${"9c".repeat(32)}`;

export interface MockProgram {
  program: ProgramSpec;
  image: string;
}

type SeedProgram = Partial<ServerStatus> & MockProgram & { name: string; displayName: string; phase: "Running" | "Stopped" };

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
      { name: "voice", protocol: "udp", host: "survival", port: 24454, remotePort: 24454 },
      { name: "nas", protocol: "tcp", host: "192.168.1.20", port: 5000, remotePort: 0 },
    ] satisfies FrpTunnel[],
    otherProxies: ["status-page"],
  };
  return { ...settings, revision: revisionOf(settings) };
}

export function seedPrograms(): SeedProgram[] {
  return [
    {
      name: "frp",
      displayName: "公网隧道",
      phase: "Running",
      program: { commandLine: "frpc -c frpc.toml" },
      image: `docker.io/fatedier/frpc:v0.73.0@${PINNED}`,
      memory: "128Mi",
      storageSize: "1Gi",
      tags: ["网络"],
    },
    {
      name: "chat-bridge",
      displayName: "群聊转发",
      phase: "Running",
      program: { commandLine: "java -XX:MaxRAMPercentage=75 -XX:+ExitOnOutOfMemoryError -jar bridge.jar" },
      image: `docker.io/library/eclipse-temurin:21-jre@${PINNED}`,
      memory: "512Mi",
      storageSize: "5Gi",
    },
    {
      name: "website",
      displayName: "官网",
      phase: "Stopped",
      program: {
        mounts: [
          { path: "/etc/nginx/conf.d", source: "conf.d" },
          { path: "/usr/share/nginx/html", source: "html" },
        ],
        openToServers: true,
      },
      image: `docker.io/library/nginx:1.29@${PINNED}`,
      extraPorts: [{ protocol: "TCP", port: 80, nodePort: 30480, address: "203.0.113.10:30480" }],
      memory: "256Mi",
      storageSize: "5Gi",
    },
  ];
}

function pinned(image: string): string {
  return image.includes("@") ? image : `${image}@${PINNED}`;
}

/** newProgram returns null for a program the platform would refuse. */
export function newProgram(req: CreateProgramRequest): MockProgram | null {
  const { image, commandLine, runAs, mounts, openToServers } = req;
  if (!image.trim() || (commandLine && req.args?.length)) return null;
  return { program: { commandLine, runAs, mounts, openToServers }, image: pinned(image) };
}

export function patchedProgram(current: MockProgram, patch: ProgramPatch): MockProgram | null {
  const { image = current.image, args, ...fields } = patch;
  return newProgram({ ...current.program, ...fields, image, args, memory: "", storage: "" });
}

/** savedFrp returns null for settings the platform would refuse. */
export function savedFrp(current: FrpSettings, req: FrpSettingsRequest): FrpSettings | null {
  if (!req.serverAddr || !req.serverPort) return null;
  const settings = {
    serverAddr: req.serverAddr,
    serverPort: req.serverPort,
    user: req.user ?? "",
    tokenSet: req.token === undefined ? current.tokenSet : req.token !== "",
    tunnels: req.tunnels,
    otherProxies: current.otherProxies,
  };
  return { ...settings, revision: revisionOf(settings) };
}
