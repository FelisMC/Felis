# Felis Helm Chart (100% Containerized Deployment)

Zero host scripts, zero Docker on target servers, zero `/etc/felis` host files, zero systemd timers.

## 1. Install k3s (Base Runtime)

On any Linux host (Ubuntu, Debian, Rocky Linux, amd64 or arm64):

```bash
curl -sfL https://get.k3s.io | sh -
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
```

## 2. Install Felis via Helm

### Release / Production
```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --namespace felis --create-namespace \
  --set domain=example.com \
  --set image.tag=latest
```

### Dev Channel (`main` branch auto-built on GHCR)
```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --namespace felis --create-namespace \
  --set domain=example.com \
  --set image.tag=dev
```

### Cloudflare Tunnel Mode (Origin NodePort Closed)
```bash
helm upgrade --install felis oci://ghcr.io/felismc/charts/felis \
  --namespace felis --create-namespace \
  --set domain=example.com \
  --set access.mode=cloudflare \
  --set access.cloudflareTunnelToken=<YOUR_TUNNEL_TOKEN>
```

## 3. Get Your One-Time Web `/setup` Link

```bash
kubectl -n felis exec deploy/felis-api -- felis setup-link -config /etc/felis/felis.toml
```

## 4. Add Worker Nodes (Native k3s)

On the worker host:

```bash
curl -sfL https://get.k3s.io | \
  K3S_URL=https://<CONTROLLER_IP>:6443 \
  K3S_TOKEN=<CONTROLLER_NODE_TOKEN> \
  sh -s - agent --node-taint felis.lolicon.best/unapproved=true:NoSchedule
```

Then approve the worker node directly in the Felis Web panel (**Nodes -> Approve**).

## 5. Felis-nano (No k3s Required)

Use `deploy/nano/docker-compose.yml` for standalone multi-Yggdrasil login control.
