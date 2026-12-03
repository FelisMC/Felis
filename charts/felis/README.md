# Felis Helm Chart (100% Containerized Deployment)

Zero host config files, zero Docker on target servers, zero systemd timers.

## 1. Quick Install (Recommended)

On any Linux host (Ubuntu, Debian, Rocky Linux, amd64 or arm64):

```bash
# Stable
curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash

# Dev channel
curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --dev
```

Then open the printed one-time Web `/setup` URL to configure domain, Cloudflare Tunnel / reverse proxy, SMTP, and S3 in the browser.

## 2. Manual Helm Install (Existing k3s / Kubernetes)

```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --namespace felis --create-namespace
```

Dev channel:

```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --devel --namespace felis --create-namespace \
  --set image.tag=dev
```

## 3. Get Your One-Time Web `/setup` Link

```bash
kubectl -n felis exec deploy/felis-api -- felis setup-link
```

## 4. Add Worker Nodes

Install worker software on the worker host (no controller IP or token needed at install time):

```bash
curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker
```

Bind the worker to the controller:

```bash
sudo felis node join
```

Then approve the worker node in the Felis Web panel (**Nodes -> Approve**).

## 5. Felis-nano (No k3s Required)

Use `deploy/nano/docker-compose.yml` for standalone multi-Yggdrasil login control.
