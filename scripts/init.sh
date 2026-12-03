#!/bin/sh
# Run in the unpacked project. Never replaces an existing configuration or token.
set -eu
cd "$(dirname "$0")/.."
umask 077
mkdir -p config data
if [ ! -f config/station.json ]; then cp station.example.json config/station.json; fi
if [ ! -f config/access.token ]; then
  od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > config/access.token
  printf '\n' >> config/access.token
fi
printf '%s\n' '已准备 config/station.json、config/access.token 和 data/。'
printf '%s\n' '先填写本户参数，再按 docs/synology.md 设置目录所有者和启动项目。'
