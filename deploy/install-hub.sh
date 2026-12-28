#!/usr/bin/env bash
# FerryNest Hub one-command installer (Linux, systemd)
#
#   curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo bash
#   curl -fsSL .../install-hub.sh | sudo DOMAIN=sync.example.com bash     # with automatic HTTPS
#
#   curl -fsSL .../install-hub.sh | sudo BASE_PORT=23080 bash             # other ports (five in a row)
#
# Run it again to update: data, settings and ports stay as they are.
#
# Installs the hub binary, a systemd service, downloads the client
# installers so the hub's download page works out of the box, and prints
# the URL to open.
set -euo pipefail
REPO=${FERRYNEST_REPO:-Bizenits/FerryNest}
VERSION=${VERSION:-latest}
DOMAIN=${DOMAIN:-}
SKIP_CLIENTS=${SKIP_CLIENTS:-}
BASE_PORT=${BASE_PORT:-}
ENV_FILE=/etc/ferrynest-hub.env
DATA=/var/lib/ferrynest-hub

[ "$(id -u)" = 0 ] || { echo "请用 root 运行（sudo）"; exit 1; }
case $(uname -m) in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "不支持的架构 $(uname -m)"; exit 1 ;;
esac
if [ "$VERSION" = latest ]; then BASE=https://github.com/$REPO/releases/latest/download
else BASE=https://github.com/$REPO/releases/download/v$VERSION; fi

echo "▶ 下载 FerryNest Hub ($ARCH)…"
tmp=$(mktemp -d)
curl -fsSL "$BASE/ferrynest-hub-linux-$ARCH" -o "$tmp/ferrynest-hub"
curl -fsSL "$BASE/SHA256SUMS" -o "$tmp/SHA256SUMS" && (cd "$tmp" && grep " ferrynest-hub-linux-$ARCH\$" SHA256SUMS | sed "s/ferrynest-hub-linux-$ARCH/ferrynest-hub/" | sha256sum -c -)
install -m 0755 "$tmp/ferrynest-hub" /usr/local/bin/ferrynest-hub

id ferrynest >/dev/null 2>&1 || useradd --system --home /var/lib/ferrynest-hub --shell /usr/sbin/nologin ferrynest
mkdir -p /var/lib/ferrynest-hub/downloads
chown -R ferrynest:ferrynest /var/lib/ferrynest-hub

# keep settings from an earlier install unless they are given again
get() { sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | tail -n 1 || true; }
DOMAIN=${DOMAIN:-$(get FERRYNEST_DOMAIN)}
BASE_PORT=${BASE_PORT:-$(get FERRYNEST_BASE_PORT)}
{
  grep -vE '^(FERRYNEST_DOWNLOAD_BASE|FERRYNEST_DOMAIN|FERRYNEST_BASE_PORT)=' "$ENV_FILE" 2>/dev/null || true
  echo "FERRYNEST_DOWNLOAD_BASE=https://github.com/$REPO/releases/latest"
  if [ -n "$DOMAIN" ]; then echo "FERRYNEST_DOMAIN=$DOMAIN"; fi
  if [ -n "$BASE_PORT" ]; then echo "FERRYNEST_BASE_PORT=$BASE_PORT"; fi
} > "$tmp/env"
chmod --reference="$ENV_FILE" "$tmp/env" 2>/dev/null || chmod 0644 "$tmp/env"
cp -p "$tmp/env" "$ENV_FILE"

# A new server uses 22080-22084; one from 1.4.0 or earlier keeps its ports.
# shellcheck disable=SC2046  # these values never contain spaces
PORTS=$(env $(grep -E '^FERRYNEST_(BASE_PORT|DOMAIN|HTTP|DISCO|RELAY|STUN)=' "$ENV_FILE") /usr/local/bin/ferrynest-hub --data "$DATA" --show-ports 2>/dev/null) ||
  PORTS="WEB=${DOMAIN:+443} DISCO=8443 RELAY=22067 STUN=3478 STUN2=3479" # VERSION=1.4.0 or earlier
eval "$PORTS"; WEB=${WEB:-8080}

if [ -z "$SKIP_CLIENTS" ]; then
  echo "▶ 下载客户端安装包（供 Hub 网页一键下载）…"
  for f in $(grep -oE '(FerryNest-[^ ]+(setup\.exe|mac-arm64\.dmg|mac-amd64\.dmg|linux-amd64\.tar\.gz|linux-arm64\.tar\.gz)|ferrynest_[^ ]+\.deb)' "$tmp/SHA256SUMS" 2>/dev/null); do
    curl -fsSL "$BASE/$f" -o "/var/lib/ferrynest-hub/downloads/$f" || true
  done
  chown -R ferrynest:ferrynest /var/lib/ferrynest-hub/downloads
fi

curl -fsSL "https://raw.githubusercontent.com/$REPO/main/deploy/ferrynest-hub.service" -o /etc/systemd/system/ferrynest-hub.service 2>/dev/null || cat > /etc/systemd/system/ferrynest-hub.service <<'UNIT'
[Unit]
Description=FerryNest Hub
After=network-online.target
[Service]
User=ferrynest
EnvironmentFile=-/etc/ferrynest-hub.env
ExecStart=/usr/local/bin/ferrynest-hub --data /var/lib/ferrynest-hub
Restart=on-failure
AmbientCapabilities=CAP_NET_BIND_SERVICE
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable -q ferrynest-hub
systemctl restart ferrynest-hub   # also when it was already running: use the new version

# open firewall ports when a known firewall is active
if command -v ufw >/dev/null && ufw status | grep -q active; then
  for p in "$WEB/tcp" "$DISCO/tcp" "$RELAY/tcp" "$STUN/udp" "$STUN2/udp" ${DOMAIN:+80/tcp}; do ufw allow "$p"; done
elif command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
  for p in "$WEB/tcp" "$DISCO/tcp" "$RELAY/tcp" "$STUN/udp" "$STUN2/udp" ${DOMAIN:+80/tcp}; do firewall-cmd -q --permanent --add-port="$p"; done
  firewall-cmd -q --reload
fi
rm -rf "$tmp"

IP=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || hostname -I | awk '{print $1}')
URL=${DOMAIN:+https://$DOMAIN}; URL=${URL:-http://$IP:$WEB}
# A new server has a one-time code for creating the admin account.
CODE=
for _ in $(seq 1 20); do
  [ -s /var/lib/ferrynest-hub/setup-code ] && { CODE=$(cat /var/lib/ferrynest-hub/setup-code); break; }
  sleep 0.25
done
echo
echo "✅ FerryNest Hub 已启动"
if [ -n "$CODE" ]; then
  echo "👉 在浏览器打开 $URL/#setup=$CODE 创建管理员账号，然后按页面提示添加电脑。"
  echo "   初始化码：$CODE（只能用一次，也可以在客户端里输入）"
else
  echo "👉 在浏览器打开 $URL"
fi
[ -n "$DOMAIN" ] || echo "⚠️  现在用的是没有加密的 HTTP。服务器在公网上时，请准备一个域名并用 DOMAIN=你的域名 重新运行本脚本，自动启用 HTTPS。"
echo "   外网访问要放行这些端口（云服务器在安全组放行；家里或公司在路由器做端口映射，内外端口号要相同）："
echo "     TCP ${DOMAIN:+80, }$WEB, $DISCO, $RELAY    UDP $STUN, $STUN2"
echo "   说明：https://github.com/$REPO/blob/main/docs/13-PORTS.md"
