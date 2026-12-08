// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AccessCard, ConvergeCard, CredentialsCard, ProxyCard, StorageCard } from "./HostConfigCards";
import { ForwardingDialog } from "@/components/ForwardingDialog";
import type { AsyncState } from "@/lib/hooks";
import type { HostOverview, NodeControlTask } from "@/lib/types";

const calls = vi.hoisted(() => ({ nodeTasks: vi.fn(), nodeTask: vi.fn(), startNodeTask: vi.fn() }));
vi.mock("@/lib/api", async (original) => ({ ...await original<typeof import("@/lib/api")>(), api: calls }));

const overview: HostOverview = {
  host: "ctl-a", at: "2026-10-12T00:00:00Z", version: "v1", disks: [{ path: "/var", total: 100, available: 5 }], units: [], proxy: {},
  alerts: [], databaseBackups: [], offsite: { configured: false, keyKept: false },
  settings: { dbBackupTime: "03:30", dbBackupKeep: 14, velocityXmx: "1G" },
  connection: { mode: "local", panelHost: "console.example.com", adminHost: "op.console.example.com", accessAud: "", accessTeamDomain: "", trustedProxies: [] },
  storage: { mode: "local" }, rootDomain: "example.com",
};
const state = (data: HostOverview): AsyncState<HostOverview> => ({ data, error: null, loading: false, updatedAt: 0, reload: vi.fn() });
const started = (r: NodeControlTask["request"]): NodeControlTask => ({ id: "t1", request: r, actor: "owner", state: "running", stage: "preflight", startedAt: "2026-10-12T00:00:00Z" });

beforeEach(() => {
  vi.clearAllMocks();
  calls.nodeTasks.mockResolvedValue({ available: true, tasks: [] });
  calls.startNodeTask.mockImplementation(async (r) => started(r));
  calls.nodeTask.mockImplementation(async () => started({ action: "doctor", confirmMaintenance: false }));
});

function finishInstantly() {
  calls.startNodeTask.mockImplementation(async (r) => ({ ...started(r), state: "succeeded", stage: "complete" }));
  calls.nodeTask.mockImplementation(async () => ({ ...started({ action: "doctor", confirmMaintenance: false }), state: "succeeded", stage: "complete" }));
}

function Location() {
  const { pathname, search } = useLocation();
  return <output aria-label="Location">{pathname + search}</output>;
}
function access(data: HostOverview) {
  render(<MemoryRouter><AccessCard overview={state(data)} /><Location /></MemoryRouter>);
}

async function enabled(name: string) {
  await waitFor(() => expect(screen.getByRole("button", { name })).toHaveProperty("disabled", false));
  return screen.getByRole("button", { name });
}
async function confirmDialog(name: string) {
  const dialog = await screen.findByRole("dialog");
  await userEvent.click(within(dialog).getByRole("button", { name }));
}

describe("access and domain", () => {
  it("deploys a Cloudflare Tunnel only with a tunnel token, which goes as a secret", async () => {
    const token = "eyJhIjoiYWNjdCIsInQiOiJ0dW5uZWwiLCJzIjoic2VjcmV0In0=";
    access(overview);
    await userEvent.click(screen.getByRole("radio", { name: "Cloudflare Tunnel" }));
    const apply = screen.getByRole("button", { name: "Apply access method" });
    expect(apply).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Cloudflare Tunnel token"), { target: { value: token } });
    await userEvent.click(await enabled("Apply access method"));
    await confirmDialog("Apply access method");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith({
      action: "connection-configure",
      params: { mode: "cloudflare", panelHost: "console.example.com", adminHost: "op.console.example.com", accessAud: "", accessTeamDomain: "" },
      secrets: { tunnelToken: token }, confirmMaintenance: true,
    }));
  });

  it("warns when the admin console skips Cloudflare Access and sends the application once both parts are set", async () => {
    const token = "eyJhIjoiYWNjdCIsInQiOiJ0dW5uZWwiLCJzIjoic2VjcmV0In0=";
    access(overview);
    await userEvent.click(screen.getByRole("radio", { name: "Cloudflare Tunnel" }));
    fireEvent.change(screen.getByLabelText("Cloudflare Tunnel token"), { target: { value: token } });
    expect(screen.getByText("The admin console does not check Cloudflare Access")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Access application audience (AUD) tag"), { target: { value: "4714c1358e65fe4b408ad6d432a5f878" } });
    expect(screen.getByText("The Access application details are incomplete")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Access team domain"), { target: { value: "Acme.cloudflareaccess.com" } });
    expect(screen.getByText("The admin console checks Cloudflare Access")).toBeTruthy();
    await userEvent.click(await enabled("Apply access method"));
    await confirmDialog("Apply access method");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith(expect.objectContaining({
      params: expect.objectContaining({ accessAud: "4714c1358e65fe4b408ad6d432a5f878", accessTeamDomain: "acme.cloudflareaccess.com" }),
    })));
  });

  it("lists extra reverse-proxy addresses and refuses entries that are not addresses", async () => {
    const proxied = { ...overview, connection: { ...overview.connection, mode: "reverse-proxy" as const, trustedProxies: ["203.0.113.0/24"] } };
    access(proxied);
    const list = screen.getByLabelText("Additional trusted proxy addresses");
    expect((list as HTMLTextAreaElement).value).toBe("203.0.113.0/24");
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    fireEvent.change(list, { target: { value: "203.0.113.0/24\nproxy.example.com" } });
    expect(screen.getByText(/Each entry must be an IP address or CIDR range/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    fireEvent.change(list, { target: { value: "203.0.113.0/24\n2400:cb00::/32" } });
    await userEvent.click(await enabled("Apply access method"));
    await confirmDialog("Apply access method");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith(expect.objectContaining({
      params: expect.objectContaining({ mode: "reverse-proxy", trustedProxies: "203.0.113.0/24,2400:cb00::/32" }),
    })));
  });

  it("refuses an admin console hostname outside the panel hostname and says passkeys need it", async () => {
    access(overview);
    await userEvent.click(screen.getByRole("radio", { name: "Own reverse proxy" }));
    fireEvent.change(screen.getByLabelText("Panel hostname"), { target: { value: "play.example.com" } });
    fireEvent.change(screen.getByLabelText("Admin console hostname"), { target: { value: "admin.example.com" } });
    expect(screen.getByText(/Passkeys are bound to the panel hostname/).textContent).toContain("op.play.example.com");
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Admin console hostname"), { target: { value: "admin.play.example.com" } });
    expect(screen.queryByText(/Passkeys are bound to the panel hostname/)).toBeNull();
    await enabled("Apply access method");
  });

  it("says which hostname is malformed instead of only greying out the apply button", async () => {
    access(overview);
    const apply = () => screen.getByRole("button", { name: "Apply access method" });
    fireEvent.change(screen.getByLabelText("Panel hostname"), { target: { value: "ss.c" } });
    expect(screen.getByLabelText("Panel hostname").getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByText(/Enter a full hostname/)).toBeTruthy();
    expect(apply()).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Panel hostname"), { target: { value: "console.example.com" } });
    fireEvent.change(screen.getByLabelText("Admin console hostname"), { target: { value: "op-.console.example.com" } });
    expect(screen.getByLabelText("Admin console hostname").getAttribute("aria-invalid")).toBe("true");
    expect(apply()).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Admin console hostname"), { target: { value: "ops.console.example.com" } });
    expect(screen.queryByText(/Enter a full hostname/)).toBeNull();
    await enabled("Apply access method");
  });

  it("asks for an admin console hostname on a domainless install and hands off to it after applying", async () => {
    access({ ...overview, rootDomain: "", connection: { ...overview.connection, panelHost: "", adminHost: "" } });
    fireEvent.change(screen.getByLabelText("Panel hostname"), { target: { value: "console.example.net" } });
    expect(screen.getByText(/Enter an admin console hostname/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Admin console hostname"), { target: { value: "op.console.example.net" } });
    await userEvent.click(await enabled("Apply access method"));
    expect(within(await screen.findByRole("dialog")).getByText(/admin console moves to op\.console\.example\.net/)).toBeTruthy();
    await confirmDialog("Apply access method");
    await waitFor(() => expect(screen.getByLabelText("Location").textContent).toBe(
      "/console-moved?host=op.console.example.net&mode=local&from=platform&task=t1",
    ));
  });

  it("moves to a reverse proxy and changes the domain after confirmation", async () => {
    finishInstantly();
    access(overview);
    expect(screen.getByRole("button", { name: "Apply access method" })).toHaveProperty("disabled", true);
    await userEvent.click(screen.getByRole("radio", { name: "Own reverse proxy" }));
    await userEvent.click(await enabled("Apply access method"));
    await confirmDialog("Apply access method");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "connection-configure", params: { mode: "reverse-proxy", panelHost: "console.example.com", adminHost: "op.console.example.com", trustedProxies: "" }, secrets: undefined, confirmMaintenance: true }));
    fireEvent.change(screen.getByLabelText("Switch to a new root domain (leave blank to keep current)"), { target: { value: "123.c" } });
    expect(screen.getByText(/full domain name/i)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Change domain" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Switch to a new root domain (leave blank to keep current)"), { target: { value: "example.com" } });
    expect(screen.getByRole("button", { name: "Change domain" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Switch to a new root domain (leave blank to keep current)"), { target: { value: "play.example.org" } });
    await userEvent.click(await enabled("Change domain"));
    await confirmDialog("Change domain");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenLastCalledWith({ action: "domain-set", params: { domain: "play.example.org" }, confirmMaintenance: true }));
  });
});

describe("upload storage", () => {
  it("moves uploads to a bucket with its keys as secrets", async () => {
    const o = state(overview);
    render(<StorageCard overview={o} />);
    await userEvent.click(screen.getByRole("radio", { name: "S3-compatible bucket" }));
    fireEvent.change(screen.getByLabelText("Endpoint"), { target: { value: "https://s3.example.com" } });
    fireEvent.change(screen.getByLabelText("Bucket"), { target: { value: "uploads" } });
    fireEvent.change(screen.getByLabelText("Access key ID"), { target: { value: "AK" } });
    expect(screen.getByRole("button", { name: "Apply storage" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Secret access key"), { target: { value: "SK" } });
    await userEvent.click(await enabled("Apply storage"));
    await confirmDialog("Apply storage");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "storage-configure", params: { mode: "s3", endpoint: "https://s3.example.com", bucket: "uploads" }, secrets: { accessKey: "AK", secretKey: "SK" }, confirmMaintenance: true }));
    await waitFor(() => expect(o.reload).toHaveBeenCalled());
  });
});

describe("credentials, proxy and completion", () => {
  it("rotates the chosen credential after naming what it interrupts", async () => {
    render(<CredentialsCard />);
    const row = screen.getByText("Forwarding secret").closest("li")!;
    await waitFor(() => expect(within(row).getByRole("button", { name: "Rotate" })).toHaveProperty("disabled", false));
    await userEvent.click(within(row).getByRole("button", { name: "Rotate" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/all players are disconnected/)).toBeTruthy();
    await userEvent.click(within(dialog).getByRole("button", { name: "Rotate" }));
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "rotate-token", params: { kind: "forwarding" }, confirmMaintenance: true }));
  });

  it("takes a proxy heap between 256M and 64G", async () => {
    render(<ProxyCard overview={state(overview)} />);
    const input = screen.getByLabelText("Heap ceiling");
    for (const bad of ["128M", "65G", "1T", "1G"]) {
      fireEvent.change(input, { target: { value: bad } });
      expect(screen.getByRole("button", { name: "Apply" })).toHaveProperty("disabled", true);
    }
    fireEvent.change(input, { target: { value: "2g" } });
    await userEvent.click(await enabled("Apply"));
    await confirmDialog("Apply");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "host-settings", params: { velocityXmx: "2G" }, confirmMaintenance: true }));
  });

  it("fills in older servers, asking first when it turns RCON on", async () => {
    finishInstantly();
    render(<ConvergeCard />);
    await userEvent.click(await enabled("Run completion"));
    expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "converge", params: { userRcon: "false" }, confirmMaintenance: false });
    await userEvent.click(screen.getByRole("switch", { name: "Enable RCON on older user servers" }));
    await userEvent.click(await enabled("Run completion"));
    await confirmDialog("Run completion");
    await waitFor(() => expect(calls.startNodeTask).toHaveBeenLastCalledWith({ action: "converge", params: { userRcon: "true" }, confirmMaintenance: true }));
  });
});

describe("server forwarding", () => {
  it("warns before legacy forwarding and confirms it", async () => {
    render(<ForwardingDialog serverName="legacy18" legacy={false} onUpdated={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: /Forwarding mode/ }));
    expect(screen.queryByText(/trusts any identity/)).toBeNull();
    await userEvent.click(screen.getByRole("switch", { name: "Use legacy forwarding" }));
    expect(screen.getByText(/trusts any identity/)).toBeTruthy();
    await userEvent.click(await enabled("Save"));
    expect(calls.startNodeTask).toHaveBeenCalledWith({ action: "server-forwarding", params: { server: "legacy18", legacy: "true" }, confirmMaintenance: true });
  });
});
