# Felis Helm Chart (100% Containerized Deployment)

Zero host config files, zero Docker on target servers, zero systemd timers.

## 1. Quick Install (Recommended)

On any Linux host (Ubuntu, Debian, Rocky Linux, amd64 or arm64):

```bash
# Add --accept-eula to accept https://aka.ms/MinecraftEULA and enable the lobby during installation
curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --dev
```

The installer sets up k3s, Helm, `/etc/profile.d/felis.sh` (`KUBECONFIG`), and `/usr/local/bin/felis`, then prints your one-time Web `/setup` URL to set up Owner sign-in in the browser; the domain, Cloudflare Tunnel / reverse proxy, S3 and SMTP are optional there.

## 2. Common Commands on the Controller

```bash
sudo felis setup-link            # print the one-time Web /setup link on first use
sudo felis setup-link -new-link  # replace an expired or lost /setup link
sudo felis status                # check control-plane pods, services, cronjobs & the state of each server
sudo felis doctor                # run every health check
sudo felis logs                  # tail felis-api logs (or: sudo felis logs operator / postgres)
sudo felis node token            # generate a worker join token
sudo felis node list             # list cluster nodes
```

## 3. Manual Helm Install (Existing k3s / Kubernetes)

Release charts pin `image.digest` to the built container digest (falling back to `.Chart.AppVersion` when installing from source):

```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --version 0.1.0 --namespace felis --create-namespace
```

Dev channel (explicit opt-in only; add `--set velocity.lobbyEula=true` to accept the Minecraft EULA and start the lobby during install):

```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --version '>=0.0.0-main.0 <0.0.0-n' --namespace felis --create-namespace
```

With Helm 4, add `--server-side=false` to each `helm upgrade`, as the installer does: a server-side apply fails on every chart field the panel has changed. Helm 3 has no such flag.

Helm installs the `MinecraftServer` CRD with the first release and never updates it. Before each upgrade, apply the CRD of the version you upgrade to; an upgrade over an older CRD stops with this command and changes nothing:

```bash
helm show crds oci://ghcr.io/felismc/charts/felis --version <version> \
  | kubectl apply --server-side --force-conflicts -f -
```

Without the host `felis` wrapper:

```bash
kubectl -n felis exec deploy/felis-api -- felis setup-link
```

## 4. Add Worker Nodes

On the controller, allowlist the worker IP or CIDR for k3s control-plane/VXLAN firewall rules and generate a single-use join token:

```bash
sudo felis node allow-peer <worker-ip>
sudo felis node token
```

Install worker software on the worker host (no controller IP or token needed at install time), then bind it:

```bash
curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker --dev
sudo felis node join
```

Then run the install command again on the controller, with `--dev` or `--version` as before. It turns on multi-node mode and lets the worker pull server images; with `--dev` it also updates to the latest snapshot, and an update disconnects online players.

Finally, approve the worker node in the Felis Web panel under **Platform settings -> Distributed -> Cluster nodes**.

Rerunning the worker install command on a joined worker updates its k3s; the node stays joined and needs no new token or approval.

## 5. Felis-nano (No k3s Required)

Use `deploy/nano/docker-compose.yml` for standalone multi-Yggdrasil login control.
