# 群晖安装：DS1621+ 与 DSM 7.x

DS1621+ 使用 x86_64 CPU，本项目选择 `linux/amd64`。DSM 需能安装 Container Manager；本文同时适用于 DSM 7.4，具体菜单文字随套件版本略有变化。镜像在 Linux x86_64 验证，DSM 实机验收按文末步骤完成。

## 1. 先确认接线与本户参数

准备一份仅自己保存的记录：原室内机 IP、掩码、SIP 用户及端口、本户栋/单元/楼层/户号、允许操作的门口机 IP/SIP 用户、梯控参数。向物业或从本人室内机的合法配置中取得，不根据别人房号猜测。SIP 用户与 `build` / `unit` 的编码不一定能互相推算。

门禁线必须是设备说明中的 **以太网 DATA 数据线**。有些门禁通过分线器或网线提供非标准被动供电；未确认前不要把带电混合线插入 NAS。保留原接线照片，使用合适的数据/供电分离设备。

```text
家庭路由器 ── 群晖家庭网口（原有管理 IP / 默认网关 / DNS）
门禁 DATA ── 群晖独立门禁网口（原室内机地址 / 掩码，无网关）
                 └─ DoorLink（host 网络，明确绑定两侧 IP）
Home Assistant ── 家庭网 ── DoorLink HTTP API
```

选择一个空闲 LAN 口，例如未使用的 LAN 1 或 LAN 2；以 DSM 网络界面与实际插口为准。`169.254.*.*` 是未获取地址时的自动地址，不能当成门禁地址。门禁口不能与家庭网口做 Bond、桥接或加入相同的虚拟交换网络。

本方案接管本户室内机身份。**启用 DoorLink 前断开原室内机的数据连接**，避免重复 IP / SIP 身份争抢来电。保留原设备，出现问题可恢复。

## 2. 配置 DSM 网络和防火墙

在“控制面板 → 网络 → 网络界面”编辑选定门禁口：

1. 使用静态 IPv4，填写原室内机的 IP 和掩码。
2. 门禁口不填写默认网关，不启用 DHCP；默认网关和 DNS 继续使用家庭网口。不要为了门禁更改整个 NAS 的默认出口。
3. 不为门禁口启用 DHCP 服务、Internet 共享或向家庭网转发。若门禁与家庭网网段重叠，先解决地址/路由冲突，不能照此双网口配置直接启动。
4. 家庭网管理 IP 固定或设置 DHCP 保留，写入 `http_listen`。不要使用 `0.0.0.0`。

**防火墙必须限制门禁侧访问 NAS。** host 网络不会隔离 DSM 自身的 SMB、SSH 和管理页面。先保留家庭网管理访问，再在 DSM 防火墙中针对门禁接口按顺序添加：

| 来源 | 允许到 NAS 的流量 |
|---|---|
| 已配置门口机 IP | UDP SIP 端口（通常 5060） |
| 已配置门口机 IP | UDP 8400、8420（组播/广播发现） |
| 已配置门口机 IP | UDP RTP 动态端口范围，以 NAS 的 `cat /proc/sys/net/ipv4/ip_local_port_range` 为准 |
| 其他门禁侧流量 | 拒绝，包括 DSM、SSH、SMB、DoorLink 网页端口 |

交换机若启用 IGMP snooping，需保证门禁接口的组播成员报告和查询正常；发现组为 `238.9.9.1`。不要把全门禁网段加入 NAS 管理白名单。家庭网防火墙只需让 HA 和本人设备访问网页/API 端口（示例 18080）。程序不修改防火墙或转发设置。

若当前 DSM 套件/网络配置无法落实接口隔离，先停止接线，改用隔离的 Linux 虚拟机与独立门禁接口部署。不能以“程序只绑定家庭 IP”替代 NAS 整机防火墙。

## 3. 准备项目文件

从 [Releases](https://github.com/wangrui1hao/doorlink/releases) 下载发行包：

- `doorlink-v*-linux-amd64.tar.gz`：程序、Compose、说明和样例。
- `doorlink-v*-image.tar.gz`：可在 Container Manager 导入的离线镜像。
- `SHA256SUMS`：校验和。

在自己的群晖 File Station 创建目录，例如 `/volume1/docker/doorlink`，将程序包解压进去。此路径只是安装示例；不要将个人目录提交到 GitHub。

推荐通过 SSH 在项目目录执行：

```sh
sh scripts/init.sh
```

脚本不会覆盖已有配置或令牌。也可手工复制 `station.example.json` 为 `config/station.json`，并使用密码管理器产生至少 32 个随机字符，保存为 `config/access.token`，不要使用样例字符串。

编辑 `config/station.json`：

- `http_listen`：NAS 的**家庭网 IP** 加 `:18080`。
- `device.sip`：本人室内机的 SIP 用户及**门禁口 IP**、端口。
- `device.stations`：本人有权限使用的门口机列表，`name` 可自定义。
- `family`、`floor`、`dnake_control`：全部替换为本户真实参数，详见[配置说明](configuration.md)。
- 容器中的 `access_token_file` 保持 `/config/access.token`，`data_dir` 保持 `/data`。
- 初次验收保持没有 `auto` 字段。

镜像默认以 UID/GID `65532:65532` 运行。SSH 在项目目录内设置权限：

```sh
sudo chown -R 65532:65532 config data
sudo chmod 700 config data
sudo chmod 600 config/station.json config/access.token
```

只对这两个项目子目录操作，不能递归修改整个共享文件夹。DSM ACL 若另有限制，需同时允许该运行身份读配置、读写录像。也可用专门的 DSM 账号 UID/GID，写入项目 `.env` 的 `DOORLINK_UID` / `DOORLINK_GID`，并让目录所有者匹配。不要用 `chmod 777`。

## 4. 导入镜像并启动

在 Container Manager → 映像 → 新增/从文件导入，选择离线镜像包，确认导入标签为 `doorlink:local`。若界面不能直接解压 `.gz`，先解压为 `.tar` 再导入。CLI 等效命令：

```sh
gzip -dc doorlink-v0.1.0-image.tar.gz | sudo docker load
```

复制 `compose.yaml` 为 `docker-compose.yml`，**离线导入时删除其中 `build: .` 这一行**；其余保留，尤其是 `network_mode: host`、卷挂载和运行身份。Container Manager → 项目 → 新增，路径选择项目目录，来源选现有 `docker-compose.yml`，创建并启动。

不要添加 `ports`，host 模式不使用端口映射；也不要启用 privileged、NET_ADMIN 或挂载 Docker socket。官方模式说明见 [Docker host networking](https://docs.docker.com/engine/network/drivers/host/)；群晖项目入口见 [Container Manager Project](https://kb.synology.com/en-global/DSM/help/ContainerManager/docker_project)。

源码构建者可保留 `build: .`，使用“构建项目”或 `sudo docker compose up -d --build`；需要下载 Go 基础镜像和模块。旧版命令可能是 `docker-compose`。

首次启动前可做配置校验（命令不监听网络或控制设备）：

```sh
sudo docker compose run --rm doorlink -config /config/station.json -check
sudo docker compose up -d
sudo docker compose logs --tail=50 doorlink
```

成功后访问 `http://家庭网IP:18080/`，输入 `config/access.token` 内容。页面显示“服务在线、本地发现就绪”；此时仅证明软件启动。

## 5. 接入 HA 与现场验收

按 [Home Assistant 说明](home-assistant.md)导入包和看板。依次在有现场观察者的情况下测试：

1. 门口机呼叫本户，网页和 HA 显示来电，其他住户呼叫不响应。
2. 不按开门，确认默认不会自动开门；正常结束后出现录像。
3. 手动确认一次开门，在现场确认门锁动作。
4. 单独测试电梯下行；SIP 受理与电梯到站分别记录。
5. 检查录像从头播放、手机下载；配置手机通知后检查真实锁屏收件。
6. 重启容器，确认录像保留、HA 状态恢复；重启 NAS 后再检查网口 IP、防火墙及容器自启。

日常建议通过 DSM 的 HTTPS 反向代理访问网页；上游指向家庭网 IP 和端口，证书要被客户端信任。HTTP 模式令牌明文传输，只适合可信家庭网内初次测试。不要将此 API 直接做公网端口转发，远程使用已有 HA 的安全访问方式或 VPN。

恢复：先停止 DoorLink 项目，再拔出 NAS 门禁线、恢复原室内机数据接线。避免两个相同身份同时在线。项目停止不会修改 DSM 网络，若为测试新增网口配置和防火墙规则，按自己的修改记录恢复。
