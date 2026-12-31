import type { FrpSettings, FrpSettingsRequest, FrpTunnel, ProgramReach } from "@/lib/types";
import { addressShape } from "./program.utils";

export const DEFAULT_FRP_PORT = "7000";
export const DEFAULT_GAME_PORT = "25565";

/** Mirror the limits in internal/api/frp.go. */
export const MAX_TUNNELS = 64;
export const MAX_TUNNEL_NAME = 64;
export const MAX_FRP_TOKEN = 512;

const HOST_RE = /^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$/i;

export function frpHostValid(host: string): boolean {
  return HOST_RE.test(host) || (host.includes(":") && addressShape(host));
}

/** parsePort reads a port, or null for anything else. */
export function parsePort(text: string): number | null {
  const port = /^\d{1,5}$/.test(text.trim()) ? Number(text) : 0;
  return port >= 1 && port <= 65535 ? port : null;
}

export type TunnelTarget = "game" | "server" | "address";

/** TunnelDraft is one row of the form, with its ports as typed. */
export interface TunnelDraft {
  /** Identifies the row while its name is being edited. */
  id: string;
  name: string;
  protocol: FrpTunnel["protocol"];
  target: TunnelTarget;
  server: string;
  address: string;
  port: string;
  /** Empty lets the frp server choose. */
  remotePort: string;
}

export interface FrpDraft {
  serverAddr: string;
  serverPort: string;
  user: string;
  /** null keeps the stored token. */
  token: string | null;
  tunnels: TunnelDraft[];
}

function targetOf(tunnel: FrpTunnel): TunnelTarget {
  if (tunnel.gameEntry) return "game";
  return tunnel.server ? "server" : "address";
}

export function frpDraft(saved: FrpSettings): FrpDraft {
  return {
    serverAddr: saved.serverAddr,
    serverPort: saved.serverPort ? String(saved.serverPort) : DEFAULT_FRP_PORT,
    user: saved.user,
    token: null,
    tunnels: saved.tunnels.map((tunnel) => ({
      id: tunnel.name,
      name: tunnel.name,
      protocol: tunnel.protocol,
      target: targetOf(tunnel),
      server: tunnel.server ?? "",
      address: tunnel.address ?? "",
      port: tunnel.port ? String(tunnel.port) : "",
      remotePort: tunnel.remotePort ? String(tunnel.remotePort) : "",
    })),
  };
}

/** newTunnelName is the first free name of the form <stem>, <stem>-2 and so on. */
export function newTunnelName(stem: string, tunnels: readonly TunnelDraft[]): string {
  const taken = new Set(tunnels.map((tunnel) => tunnel.name));
  let name = stem;
  for (let n = 2; taken.has(name); n++) name = `${stem}-${n}`;
  return name;
}

export type TunnelIssue = "name" | "name_taken" | "server" | "address" | "port" | "remote_port";

/** tunnelIssue names the first thing wrong with a row. */
export function tunnelIssue(tunnel: TunnelDraft, all: readonly TunnelDraft[]): TunnelIssue | null {
  const name = tunnel.name.trim();
  if (!name || name.length > MAX_TUNNEL_NAME) return "name";
  if (all.some((other) => other.id !== tunnel.id && other.name.trim() === name)) return "name_taken";
  if (tunnel.target === "server" && !tunnel.server) return "server";
  if (tunnel.target === "address" && !addressShape(tunnel.address.trim())) return "address";
  if (tunnel.target !== "game" && parsePort(tunnel.port) === null) return "port";
  if (tunnel.remotePort.trim() && parsePort(tunnel.remotePort) === null) return "remote_port";
  return null;
}

export function frpDraftValid(draft: FrpDraft): boolean {
  return (
    frpHostValid(draft.serverAddr.trim()) &&
    parsePort(draft.serverPort) !== null &&
    draft.tunnels.every((tunnel) => tunnelIssue(tunnel, draft.tunnels) === null)
  );
}

function tunnelRequest(tunnel: TunnelDraft): FrpTunnel {
  const base = { name: tunnel.name.trim(), remotePort: parsePort(tunnel.remotePort) ?? 0 };
  const port = parsePort(tunnel.port) ?? undefined;
  switch (tunnel.target) {
    case "game":
      return { ...base, protocol: "tcp", gameEntry: true };
    case "server":
      return { ...base, protocol: tunnel.protocol, server: tunnel.server, port };
    case "address":
      return { ...base, protocol: tunnel.protocol, address: tunnel.address.trim(), port };
  }
}

/** frpRequest turns a valid draft into the request body. */
export function frpRequest(draft: FrpDraft, revision: string): FrpSettingsRequest {
  return {
    serverAddr: draft.serverAddr.trim(),
    serverPort: parsePort(draft.serverPort)!,
    user: draft.user.trim(),
    ...(draft.token !== null && { token: draft.token.trim() }),
    tunnels: draft.tunnels.map(tunnelRequest),
    revision,
  };
}

/** tunnelTargets lists where the caller may lead a new tunnel; administrators grant the game entry and private networks. */
export function tunnelTargets(staff: boolean, reach: ProgramReach | undefined): TunnelTarget[] {
  return [
    ...(staff || reach?.gameEntry ? (["game"] as const) : []),
    "server",
    ...(staff || reach?.cidrs?.length ? (["address"] as const) : []),
  ];
}
