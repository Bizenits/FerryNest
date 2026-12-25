#!/usr/bin/env bash
# FerryNest Hub one-command installer (Linux, systemd)
#
#   curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo bash
#   curl -fsSL .../install-hub.sh | sudo DOMAIN=sync.example.com bash     # with automatic HTTPS
#
# Installs the hub binary, a systemd service, downloads the client
# installers so the hub's download page works out of the box, and prints
# the URL to open.
set -euo pipefail
REPO=${FERRYNEST_REPO:-Bizenits/FerryNest}
VERSION=${VERSION:-latest}
DOMAIN=${DOMAIN:-}
SKIP_CLIENTS=${SKIP_CLIENTS:-}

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

{
  echo "FERRYNEST_DOWNLOAD_BASE=https://github.com/$REPO/releases/latest"
  [ -n "$DOMAIN" ] && echo "FERRYNEST_DOMAIN=$DOMAIN"
} > /etc/ferrynest-hub.env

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
systemctl enable --now ferrynest-hub

# open firewall ports when a known firewall is active
if command -v ufw >/dev/null && ufw status | grep -q active; then
  ufw allow 8080/tcp; ufw allow 8443/tcp; ufw allow 22067/tcp; ufw allow 3478:3479/udp
  [ -n "$DOMAIN" ] && { ufw allow 80/tcp; ufw allow 443/tcp; }
elif command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
  for p in 8080/tcp 8443/tcp 22067/tcp 3478-3479/udp; do firewall-cmd -q --permanent --add-port=$p; done
  [ -n "$DOMAIN" ] && firewall-cmd -q --permanent --add-service=http --add-service=https
  firewall-cmd -q --reload
fi
rm -rf "$tmp"

IP=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || hostname -I | awk '{print $1}')
URL=${DOMAIN:+https://$DOMAIN}; URL=${URL:-http://$IP:8080}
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
echo "   云服务器请在安全组放行：TCP 8080, 8443, 22067；UDP 3478-3479${DOMAIN:+；TCP 80, 443}"
