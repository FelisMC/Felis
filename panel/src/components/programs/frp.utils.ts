import { SERVER_NAME_PARAM } from "@/lib/params";
import type { FrpSettings, FrpSettingsRequest, FrpTunnel, ServerExtraPortRequest } from "@/lib/types";

const DEFAULT_FRP_PORT = "7000";
const GAME_PORT = "25565";

/** Mirror the limits in internal/api/frp.go. */
export const MAX_TUNNELS = 64;
export const MAX_TUNNEL_NAME = 64;
export const MAX_FRP_TOKEN = 512;

const HOST_RE = /^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$/i;
const IPV6_SHAPE_RE = /^[0-9a-f:.]*:[0-9a-f:.]*$/i;

export function frpHostValid(host: string): boolean {
  return HOST_RE.test(host) || IPV6_SHAPE_RE.test(host);
}

/** parsePort reads a port, or null for anything else. */
export function parsePort(text: string): number | null {
  const port = /^\d{1,5}$/.test(text.trim()) ? Number(text) : 0;
  return port >= 1 && port <= 65535 ? port : null;
}

export const TUNNEL_TARGETS = ["game", "server", "address"] as const;
export type TunnelTarget = (typeof TUNNEL_TARGETS)[number];

/** TunnelDraft is one row of the form, with its ports as typed. */
export interface TunnelDraft {
  /** Identifies the row while its name is being edited. */
  id: string;
  name: string;
  protocol: FrpTunnel["protocol"];
  target: TunnelTarget;
  /** The name of a server or program, or the address; empty for the game entry. */
  host: string;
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

function targetOf({ gameEntry, host = "" }: FrpTunnel): TunnelTarget {
  if (gameEntry) return "game";
  return SERVER_NAME_PARAM.test(host) ? "server" : "address";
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
      host: tunnel.host ?? "",
      port: tunnel.port ? String(tunnel.port) : "",
      remotePort: tunnel.remotePort ? String(tunnel.remotePort) : "",
    })),
  };
}

/** newTunnel leads to the game entry through the port players need not type, until a tunnel does so already. */
export function newTunnel(id: string, program: string, tunnels: readonly TunnelDraft[]): TunnelDraft {
  const first = !tunnels.some((tunnel) => tunnel.target === "game");
  const stem = first ? `${program}-minecraft` : `${program}-tunnel`;
  const taken = new Set(tunnels.map((tunnel) => tunnel.name));
  let name = stem;
  for (let n = 2; taken.has(name); n++) name = `${stem}-${n}`;
  return {
    id,
    name,
    protocol: "tcp",
    target: first ? "game" : "server",
    host: "",
    port: "",
    remotePort: first ? GAME_PORT : "",
  };
}

export type TunnelIssue = "name" | "name_taken" | "server" | "address" | "port" | "remote_port";

/** tunnelIssue names the first thing wrong with a row. */
export function tunnelIssue(tunnel: TunnelDraft, all: readonly TunnelDraft[]): TunnelIssue | null {
  const name = tunnel.name.trim();
  if (!name || name.length > MAX_TUNNEL_NAME) return "name";
  if (all.some((other) => other.id !== tunnel.id && other.name.trim() === name)) return "name_taken";
  if (tunnel.target === "server" && !tunnel.host) return "server";
  if (tunnel.target === "address" && !frpHostValid(tunnel.host.trim())) return "address";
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
  if (tunnel.target === "game") return { ...base, protocol: "tcp", gameEntry: true };
  return { ...base, protocol: tunnel.protocol, host: tunnel.host.trim(), port: parsePort(tunnel.port) ?? undefined };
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

/** TunnelServer is a server or program that a tunnel may lead to. */
export interface TunnelServer {
  name: string;
  displayName?: string;
  extraPorts?: ServerExtraPortRequest[];
  isProgram: boolean;
}

/** unfitPort says why players or programs get nowhere through the port of a game server; a program answers on every port. */
export function unfitPort(tunnel: TunnelDraft, server: TunnelServer | undefined): "extra" | "game" | null {
  const port = parsePort(tunnel.port);
  if (!server || server.isProgram || port === null) return null;
  if (server.extraPorts?.some((extra) => extra.protocol.toLowerCase() === tunnel.protocol && extra.port === port)) return null;
  return tunnel.protocol === "tcp" && String(port) === GAME_PORT ? "game" : "extra";
}
