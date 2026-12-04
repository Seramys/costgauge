#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
GO="${GO:-go}"

mkdir -p bin
echo "building meter..."
"$GO" build -trimpath -ldflags "-s -w" -o bin/meter ./cmd/meter

echo "building meterd..."
"$GO" build -trimpath -ldflags "-s -w" -o bin/meterd ./cmd/meterd

ls -lh bin
echo ""
echo "完成。快速开始："
echo "  ./bin/meter demo"
echo "  ./bin/meter"
echo "  ./bin/meter app"
echo ""
echo "团队版："
echo "  ./bin/meterd --data ~/.meter-server"
echo ""
echo "编辑器扩展：cd vscode-extension && ./install.ps1（Windows）"
echo "Windows 托盘：powershell -ExecutionPolicy Bypass -File tray/meter-tray.ps1"