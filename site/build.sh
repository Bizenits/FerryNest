#!/usr/bin/env bash
# Wrap site/page.html into a standalone site/dist/index.html (e.g. for GitHub Pages).
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p dist
{
  echo '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">'
  echo '<style>:root{padding-top:env(safe-area-inset-top,0px);padding-bottom:env(safe-area-inset-bottom,0px)}body{margin:0}img{max-width:100%}[hidden]{display:none!important}</style></head><body>'
  cat page.html
  echo '</body></html>'
} > dist/index.html
echo "✓ site/dist/index.html"
