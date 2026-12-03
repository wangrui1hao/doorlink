# Linux x86_64 安装

需要 Linux x86_64、两个隔离的网络接口（家庭网和门禁网），以及支持本地发现的 DNAKE V3。其他操作系统、32 位 x86 和 ARM 不在此发行包的验证范围。网络与防火墙要求同[群晖安装](synology.md)。

## 容器

安装 Docker Engine / Compose，下载源码或发行包，执行 `sh scripts/init.sh`，填写本户参数并给 UID/GID 65532 适当文件权限。源码：

```sh
docker compose build
docker compose run --rm doorlink -config /config/station.json -check
docker compose up -d
```

离线镜像安装同群晖说明，先 `docker load`，再删除 Compose 的 `build` 行。服务使用 host 网络；不添加 `ports`。不需要 root 用户、特权模式或网络管理能力。

## 原生二进制

发行包中的 `doorlink` 是 `CGO_ENABLED=0`、`GOARCH=amd64`、`GOAMD64=v1` 静态程序。建立专用账号，将程序安装到 `/usr/local/bin/doorlink`；配置放在 `/etc/doorlink/station.json`，令牌放在 `/etc/doorlink/access.token`，录像目录例如 `/var/lib/doorlink`。修改 JSON 中的容器路径，使其对应实际路径，给运行账号读配置、读写录像的权限。

```sh
/usr/local/bin/doorlink -config /etc/doorlink/station.json -check
/usr/local/bin/doorlink -config /etc/doorlink/station.json
```

正式使用 systemd 监督进程，例如：

```ini
[Unit]
Description=DoorLink local intercom
After=network-online.target
Wants=network-online.target

[Service]
User=doorlink
Group=doorlink
ExecStart=/usr/local/bin/doorlink -config /etc/doorlink/station.json
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/doorlink
CapabilityBoundingSet=
UMask=0077

[Install]
WantedBy=multi-user.target
```

先创建账号和目录再启用服务。门禁地址尚未配置到网卡时程序启动会失败，这是预期保护。监听端口应大于 1023。

从源码构建：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 go build -trimpath -ldflags='-s -w' -o doorlink .
```

Go 版本及依赖以 `go.mod`、`go.sum` 为准，不需 Node.js、数据库或 FFmpeg 作为运行依赖。HTTPS 回调模式需要主机可信 CA；群晖推荐的 HA REST 接入没有这一额外回调依赖。
