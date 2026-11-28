import { describe, expect, it } from "vitest";
import {
  applyScenarioOverrides,
  applyServerFault,
  defaultMockConfig,
  requestHostname,
  resolveLoginAccount,
  type ScenarioTargetState,
  type ServerFaultId,
} from "./mockControl";
import type { ServerStatus } from "../src/lib/types";

function makeServer(name = "survival"): ServerStatus {
  return {
    name,
    subdomain: name,
    phase: "Running",
    desiredState: "Running",
    ready: true,
    playersOnline: 4,
    playersMax: 20,
    idleStopSeconds: 900,
    resumeAfterHostRestart: true,
    restartOnCrash: true,
    maxCrashRestarts: 3,
    notify: { started: false, stopped: false, problems: true },
  };
}

describe("resolveLoginAccount", () => {
  const accounts = {
    owner: { id: "owner", email: "owner@mock.felis.local" },
    admin: { id: "admin", email: "admin@mock.felis.local" },
    linked: { id: "linked", email: "linked@mock.felis.local" },
    user: { id: "user", email: "user@mock.felis.local" },
  };

  it("matches exact email, account id, and local-part aliases cleanly", () => {
    expect(resolveLoginAccount(accounts, "admin@mock.felis.local").id).toBe("admin");
    expect(resolveLoginAccount(accounts, "linked").id).toBe("linked");
    expect(resolveLoginAccount(accounts, "ADMIN@custom.domain").id).toBe("admin");
    expect(resolveLoginAccount(accounts, "user@example.com").id).toBe("user");
    expect(resolveLoginAccount(accounts, "unknown@example.com").id).toBe("owner");
    expect(resolveLoginAccount(accounts, "").id).toBe("owner");
  });
});

describe("requestHostname", () => {
  it("extracts bare hostname from IPv4, host:port, and IPv6 host headers", () => {
    expect(requestHostname("localhost:5173")).toBe("localhost");
    expect(requestHostname("panel.example.test:443")).toBe("panel.example.test");
    expect(requestHostname("[::1]:5173")).toBe("::1");
    expect(requestHostname(undefined)).toBe("localhost");
  });
});

describe("applyServerFault", () => {
  const faults: Exclude<ServerFaultId, "clear">[] = [
    "image_pull",
    "unschedulable_mem",
    "unschedulable_cpu",
    "unschedulable_pvc",
    "oom",
    "crash_loop",
    "container_config",
    "pod_missing",
    "disk_full",
    "hibernation_blocked",
    "crash_limit",
  ];

  it("applies every fault state cleanly and restores healthy Running state on clear", () => {
    const srv = makeServer();
    for (const fault of faults) {
      applyServerFault(srv, fault);
      expect(
        Boolean(srv.startup || srv.hibernation?.message || srv.autoStop || srv.diskFull || srv.crashStopped),
      ).toBe(true);
    }

    applyServerFault(srv, "clear");
    expect(srv.phase).toBe("Running");
    expect(srv.ready).toBe(true);
    expect(srv.startup).toBeUndefined();
    expect(srv.hibernation).toBeUndefined();
    expect(srv.autoStop).toBeUndefined();
    expect(srv.diskFull).toBe(false);
    expect(srv.crashStopped).toBeUndefined();
  });
});

describe("applyScenarioOverrides", () => {
  const fresh = (): ScenarioTargetState => ({
    servers: [makeServer("survival"), makeServer("lobby")],
    collaborators: {},
    backups: [{ id: "bk-1" }],
    jobs: { survival: [{ id: "j-1" }] },
    features: {
      mode: "community" as const,
      useLobby: true,
      lobbyAvailable: true,
      customImages: true,
      allowSubmissions: true,
      requireAccountLink: true,
      revision: "r1",
    },
    entryPolicy: { useLobby: true },
    selfService: { enabled: false, max_servers: null, max_cpu_milli: null, max_memory_mb: null, max_storage_gb: null, revision: "" },
    mockConfig: defaultMockConfig(),
  });

  it("configures empty, team, community, distributed, and nano presets", () => {
    const emptyState = fresh();
    applyScenarioOverrides(emptyState, "empty");
    expect(emptyState.servers).toEqual([]);
    expect(emptyState.backups).toEqual([]);

    const teamState = fresh();
    applyScenarioOverrides(teamState, "team");
    expect(teamState.features.mode).toBe("team");
    expect(teamState.features.useLobby).toBe(false);
    expect(teamState.features.customImages).toBe(false);
    expect(teamState.servers[0].protected).toBe(true);
    expect(teamState.collaborators.survival).toHaveLength(1);

    const communityState = fresh();
    applyScenarioOverrides(communityState, "community");
    expect(communityState.features.mode).toBe("community");
    expect(communityState.selfService.enabled).toBe(true);

    const distState = fresh();
    applyScenarioOverrides(distState, "distributed");
    expect(distState.mockConfig.distributed).toBe(true);

    const nanoState = fresh();
    applyScenarioOverrides(nanoState, "nano");
    expect(nanoState.mockConfig.nano).toBe(true);
  });
});
