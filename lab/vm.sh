#!/usr/bin/env bash
# Disposable KVM machines on one bridge; run as root on the runner.
set -euo pipefail

LAB=/var/lib/lab
BR=br-lab
NET=10.77.0
DOMAIN=lab.test

declare -A IMAGES=(
  [rocky9]=https://dl.rockylinux.org/pub/rocky/9/images/x86_64/Rocky-9-GenericCloud-Base.latest.x86_64.qcow2
  [rocky10]=https://dl.rockylinux.org/pub/rocky/10/images/x86_64/Rocky-10-GenericCloud-Base.latest.x86_64.qcow2
  [alma9]=https://repo.almalinux.org/almalinux/9/cloud/x86_64/images/AlmaLinux-9-GenericCloud-latest.x86_64.qcow2
  [alma10]=https://repo.almalinux.org/almalinux/10/cloud/x86_64/images/AlmaLinux-10-GenericCloud-latest.x86_64.qcow2
  [centos9]=https://cloud.centos.org/centos/9-stream/x86_64/images/CentOS-Stream-GenericCloud-9-latest.x86_64.qcow2
  [centos10]=https://cloud.centos.org/centos/10-stream/x86_64/images/CentOS-Stream-GenericCloud-10-latest.x86_64.qcow2
  [debian12]=https://cloud.debian.org/images/cloud/bookworm/latest/debian-12-genericcloud-amd64.qcow2
  [debian13]=https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2
  [ubuntu2204]=https://cloud-images.ubuntu.com/jammy/current/jammy-server-cloudimg-amd64.img
  [ubuntu2404]=https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
  [ubuntu2604]=https://cloud-images.ubuntu.com/resolute/current/resolute-server-cloudimg-amd64.img
  [fedora45]=https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images/Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2
  [leap16]=https://download.opensuse.org/distribution/leap/16.0/appliances/Leap-16.0-Minimal-VM.x86_64-Cloud.qcow2
  [arch]=https://geo.mirror.pkgbuild.com/images/latest/Arch-Linux-x86_64-cloudimg.qcow2
)

net_up() {
  mkdir -p "$LAB/out" "$LAB/images"
  ip link add "$BR" type bridge
  ip addr add "$NET.1/24" dev "$BR"
  ip link set "$BR" up
  sysctl -qw net.ipv4.ip_forward=1
  iptables -t nat -A POSTROUTING -s "$NET.0/24" ! -d "$NET.0/24" -j MASQUERADE
  iptables -I FORWARD -i "$BR" -j ACCEPT
  iptables -I FORWARD -o "$BR" -j ACCEPT
  ssh-keygen -q -t ed25519 -N '' -f "$LAB/key"
  chmod 644 "$LAB/key.pub"
  chown "${SUDO_UID:-0}" "$LAB/key" "$LAB/out"
  : > "$LAB/hosts"
  dnsmasq --interface="$BR" --bind-interfaces --except-interface=lo --domain="$DOMAIN" --no-hosts \
    --dhcp-range="$NET.10,$NET.99,255.255.255.0,12h" --dhcp-option="option:router,$NET.1" \
    --dhcp-hostsfile="$LAB/hosts" --address="/play.test/$NET.11" --server=1.1.1.1 --server=8.8.8.8 --no-resolv \
    --pid-file="$LAB/dnsmasq.pid" --log-facility="$LAB/dnsmasq.log" --log-dhcp
}

# create NAME IMAGE LAST_OCTET MEMORY_MB CPUS DISK [SECOND_DISK]
create() {
  [ -z "${7:-}" ] || qemu-img create -q -f qcow2 "$LAB/$1.extra.qcow2" "$7"
  local name="$1" image="$2" octet="$3" mem="$4" cpus="$5" disk="$6"
  local base="$LAB/images/$image" mac
  mac="$(printf '52:54:00:77:00:%02x' "$octet")"
  if [ ! -s "$base" ]; then
    curl -fsSL --retry 5 --retry-all-errors -o "$base" "${IMAGES[$image]}"
  fi
  qemu-img create -q -f qcow2 -b "$base" -F qcow2 "$LAB/$name.qcow2" "$disk"
  echo "$mac,$NET.$octet,$name" >> "$LAB/hosts"
  kill -HUP "$(cat "$LAB/dnsmasq.pid")"
  mkdir -p "$LAB/seed-$name"
  cat > "$LAB/seed-$name/user-data" <<EOF
#cloud-config
hostname: $name
disable_root: false
ssh_pwauth: false
users:
  - name: root
    ssh_authorized_keys: ["$(cat "$LAB/key.pub")"]
  - name: tester
    shell: /bin/bash
    sudo: "ALL=(ALL) NOPASSWD:ALL"
    lock_passwd: true
    ssh_authorized_keys: ["$(cat "$LAB/key.pub")"]
EOF
  printf 'instance-id: %s\nlocal-hostname: %s\n' "$name" "$name" > "$LAB/seed-$name/meta-data"
  cloud-localds "$LAB/$name.seed" "$LAB/seed-$name/user-data" "$LAB/seed-$name/meta-data"
  printf '%s %s %s %s\n' "$mac" "$mem" "$cpus" "$octet" > "$LAB/$name.conf"
  start "$name"
}

start() {
  local name="$1" mac mem cpus octet extra=()
  read -r mac mem cpus octet < "$LAB/$name.conf"
  [ ! -e "$LAB/$name.extra.qcow2" ] || extra=(-drive "file=$LAB/$name.extra.qcow2,if=virtio,cache=unsafe,discard=unmap")
  ip link show "tap-$name" >/dev/null 2>&1 || { ip tuntap add "tap-$name" mode tap; ip link set "tap-$name" master "$BR"; }
  ip link set "tap-$name" up
  qemu-system-x86_64 -name "$name" -machine q35,accel=kvm -cpu host -smp "$cpus" -m "$mem" \
    -drive "file=$LAB/$name.qcow2,if=virtio,cache=unsafe,discard=unmap" \
    -drive "file=$LAB/$name.seed,if=virtio,format=raw,readonly=on" "${extra[@]}" \
    -netdev "tap,id=n0,ifname=tap-$name,script=no,downscript=no" -device "virtio-net-pci,netdev=n0,mac=$mac" \
    -device virtio-rng-pci -display none -serial "file:$LAB/$name.console" \
    -monitor "unix:$LAB/$name.mon,server,nowait" -pidfile "$LAB/$name.pid" -daemonize
}

# off cuts the power.
off() {
  local pid
  pid="$(cat "$LAB/$1.pid")"
  kill -9 "$pid" 2>/dev/null || true
  while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
  rm -f "$LAB/$1.pid"
}

unplug() { ip link set "tap-$1" down; }
plug() { ip link set "tap-$1" up; }

case "${1:?command}" in
  net) net_up ;;
  create|start|off|unplug|plug) "$@" ;;
  *) echo "unknown command $1" >&2; exit 2 ;;
esac
