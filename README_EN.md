<div align="center">
  <h1 align="center">
    <img src="assets/felis-logo.png" alt="Felis logo" width="270"><br>
    Felis
  </h1>
  <p align="center">
    A Kubernetes-based Minecraft server hosting platform<br>
    One command to deploy; server start and stop, backups and player access are managed automatically
    <br><br>
    <a href="README.md">简体中文</a> | English
    <br>
    <a href="https://felismc.com/">Website</a> | <a href="https://docs.felismc.com/en/">Documentation</a>
  </p>
</div>

> [!CAUTION]
> **此项目仍处于早期开发阶段，您不该在任何生产环境使用该项目。若产生任何问题，贵用户的使用行为与 FelisMC 团队无任何民事刑事法律关系。**<br>
> **THIS PROJECT IS STILL WIP, YOU SHOULD DO NOT USE THIS PROJECT IN ANY PRODUCTION USAGE. WE ARE NOT RESPOND FOR ANY LEGAL OR HUMANLY PROBLEM.**

Felis is a self-hosted Minecraft server hosting platform. A single install command deploys k3s, PostgreSQL, the control plane and the Velocity game proxy on a Linux host. From then on, creating servers, starting and stopping them, backups and player access are handled in the web panel, and routine host operations can be run from the panel too.

<details>
<summary>Contents</summary>

- [Features](#features)
- [How it works](#how-it-works)
- [Getting started](#getting-started)
- [Documentation](#documentation)
- [Building from source](#building-from-source)
- [License](#license)
- [Acknowledgements](#acknowledgements)

</details>

## Features

- **One-command deployment**: the installer first checks the system, the ports and the software already on the host, then installs k3s, the database, the control plane and the game proxy. Open the setup link in a browser and set up sign-in for the Owner, and the platform is ready to use; the domain, storage, mail and other settings are optional.
- **On-demand start and stop**: a player's connection wakes the target server; the player waits in the lobby and is moved in once the server is ready. Servers with nobody online go to sleep after a set time and free their memory.
- **Web panel**: manage the console (RCON), whitelist, bans, OP and LuckPerms permissions in the browser. The file manager supports chunked uploads, downloads and world imports; scheduled tasks run commands, restarts, starts, stops or backups and warn players in game beforehand.
- **Player access**: every player joins through one Velocity game proxy, with Mojang and third-party Yggdrasil authentication sources. The login space handles authentication and account linking, the lobby offers a server menu, and the player entry policy is set in the panel.
- **Backup and restore**: manual backups, live backups and daily restore points are on by default, with backup downloads and world exports. The control-plane database is backed up daily; backups can be encrypted and synced to S3-compatible storage and used to rebuild the whole host on a new machine.
- **Server software**: servers run Paper, Purpur, Fabric, Quilt, Forge, NeoForge, vanilla or a custom jar, on the game version, build and Java version of their choice. Server files come from the official sources with their hashes checked, each version is downloaded once per cluster, and identity forwarding is configured automatically where the version supports it. The Owner can open self-service creation, letting users create their own servers within a quota.
- **Images and modpacks**: Admins can also use server images from the whitelist. Users can submit modpacks; once an Admin approves one, it is built automatically, scanned by Trivy and added to the whitelist.
- **Programs**: frp clients, Java programs and container images run next to the servers. By default they reach only the internet, and every other target is opened one by one. On a host without a public IP, players can connect through an frp server, and the platform still sees their real IP addresses.
- **Operations and alerts**: **Maintenance & Backups** in the panel gathers host status, open alerts, health checks, support bundles and updates. Host operations such as the access method, root domain, credential rotation and the off-site copy run from the panel and are recorded in the audit log. A watchdog checks the host regularly and mails the Owners when something is wrong, with an external heartbeat and Prometheus metrics.
- **Security**: passkey and email code sign-in; sensitive operations are recorded in the audit log. Game servers are network-isolated from each other, and the internal API is not exposed to the internet. The panel can be reached through your own reverse proxy or through Cloudflare Tunnel and Access.
- **Multi-node (experimental)**: a controller node directs several worker nodes, with stopped-server migration, failover and controller high availability.

## How it works

- **Servers**: each Minecraft server runs in k3s as a Kubernetes resource, with its world and server software on its own data volume. Admins create servers for users to claim, and users with a quota can create their own; users link their game identity, then manage their own servers.
- **Players**: players connect to the game proxy, which verifies the account and sends them to the target server. If the platform requires a panel account link, players without one complete it in the login space first. When the target is asleep, Felis wakes it and the player waits in the login space or the lobby.
- **Data**: accounts, server ownership, quotas and the backup index are stored in PostgreSQL running in k3s. World backups are kept in the cluster's archive store and can be synced to an off-site bucket.
- **Host**: the `felis` command and a few systemd services take care of database backups, the watchdog, off-site sync and host operations. Host operations started in the panel are run by a root service on the host with the matching command.

## Getting started

**Requirements**

- a 64-bit Linux host (`x86_64` or `aarch64`) with systemd and root access;
- CentOS Stream 9, RHEL 9, Rocky Linux 9, AlmaLinux 9, Fedora, Ubuntu, Debian 12, openSUSE or Arch Linux; the reference platforms are CentOS Stream 9 and Ubuntu 24.04 LTS;
- at least 2 vCPU, 4 GB of RAM and 40 GB of disk, enough for about 20 concurrent players; the installer creates swap space if the host has none;
- 25565/tcp (game) and 30443/tcp (panel) allowed in the cloud provider's security group. A domain is optional; without one, the IP address of the host is used.

See [Requirements](https://docs.felismc.com/en/guide/requirements) for the full list.

**Install**

1. Run the install command on the host:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --dev
   ```

   Adding `--accept-eula` accepts the [Minecraft EULA](https://aka.ms/MinecraftEULA) and enables the lobby during installation. Without it, the lobby is off and can be enabled in the panel.

2. When the installation finishes, the last line in the terminal is the setup link. It is valid for 30 minutes and can be used once. Open it in a browser and set up sign-in for the Owner. The domain, access method, storage, mail and other settings are optional and can be changed later in **Platform settings**.
3. Create a server in the panel. It starts right after its creation; once its status is **Running**, add the address shown in the panel to Minecraft and join. Without a domain, this is the IP address of the host.

For every step from preparing a host to joining the game, see [Quick start](https://docs.felismc.com/en/guide/quick-start). For the installer options, see [Installation](https://docs.felismc.com/en/guide/deployment) and [charts/felis/README.md](charts/felis/README.md).

To run game servers on more machines, see [Adding worker nodes](https://docs.felismc.com/en/guide/distributed#add-workers).

## Documentation

The full documentation is at [docs.felismc.com](https://docs.felismc.com/en/), in English and Simplified Chinese.

- **Getting started**: [Quick start](https://docs.felismc.com/en/guide/quick-start) · [Requirements](https://docs.felismc.com/en/guide/requirements) · [Installation](https://docs.felismc.com/en/guide/deployment) · [FAQ](https://docs.felismc.com/en/guide/faq)
- **Servers**: [Creating a server](https://docs.felismc.com/en/guide/create-server) · [Server software](https://docs.felismc.com/en/guide/software) · [Plugins and mods](https://docs.felismc.com/en/guide/plugins) · [Backups and restore](https://docs.felismc.com/en/guide/server-backups) · [Connecting to a server](https://docs.felismc.com/en/guide/players)
- **Platform administration**: [Users, roles and quotas](https://docs.felismc.com/en/guide/administration) · [Platform settings](https://docs.felismc.com/en/guide/platform-settings) · [Domains and HTTPS](https://docs.felismc.com/en/operations/access) · [Multi-node and high availability](https://docs.felismc.com/en/guide/distributed)
- **Operations**: [Upgrading](https://docs.felismc.com/en/operations/upgrade) · [Platform backups](https://docs.felismc.com/en/operations/backup) · [Off-site copies and moving hosts](https://docs.felismc.com/en/operations/offsite) · [Monitoring and alerts](https://docs.felismc.com/en/operations/monitoring) · [Troubleshooting](https://docs.felismc.com/en/operations/troubleshooting)
- **Reference**: [Command line](https://docs.felismc.com/en/reference/cli) · [Configuration](https://docs.felismc.com/en/reference/configuration) · [API](https://docs.felismc.com/en/reference/api) · [Architecture](https://docs.felismc.com/en/reference/architecture) · [Known limitations](https://docs.felismc.com/en/reference/limitations)
- **Development**: [Building from source](https://docs.felismc.com/en/guide/building) · [Contributing](https://docs.felismc.com/en/reference/contributing)

## Building from source

The backend is written in Go; the panel uses React and Vite:

```bash
# Backend
go build -o felis ./cmd/felis

# Panel
cd panel
npm ci
npm run build
```

Toolchain versions, building the images and plugins, and running the tests are covered in [Building from source](https://docs.felismc.com/en/guide/building).

## License

Felis is licensed under [AGPL-3.0-only](LICENSE).

1. **Derivative works must use the AGPL**: when you distribute copies of Felis or software derived from it, you must release them under AGPL-3.0 and keep the original copyright and license notices.
2. **Network services must provide the source as well** (AGPL section 13): when you offer a modified Felis to others over a network, you must give those users the complete modified source, even if you distribute no binaries. Felis is a hosting platform accessed over the network, so this clause applies to nearly every deployment.
3. **Disclaimer**: Felis is provided "as is", and the authors accept no legal liability arising from its use.

See [License](https://docs.felismc.com/en/reference/license) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for third-party licenses and Corresponding Source locations in container images and release artifacts.

## Acknowledgements

- [Kubernetes](https://kubernetes.io/): container orchestration
- [k3s](https://k3s.io/): lightweight Kubernetes distribution
- [Velocity](https://papermc.io/software/velocity): Minecraft proxy server
- [PostgreSQL](https://www.postgresql.org/): data persistence
- [Cloudflare Zero Trust](https://www.cloudflare.com/zero-trust/): zero-trust access
- [React](https://react.dev/), [Vite](https://vitejs.dev/) and [Tailwind CSS](https://tailwindcss.com/): the panel front end
- [Bubble Tea](https://github.com/charmbracelet/bubbletea): terminal user interface framework
- [Minecraft](https://www.minecraft.net/): the game Felis serves
