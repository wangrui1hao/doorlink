# 验证、排障与恢复

## 自动验证

```sh
go mod verify
go vet ./...
go test -race ./...
./scripts/rehearse.sh
```

定向测试覆盖鉴权、配置错误、住户/门口机边界、发现接口、控制链顺序与部分失败、来电入口选择、启动就绪与停止收尾、归档保留/重启/Range。演练覆盖 SIP 应答、ACK/BYE、回调、RTP 分片与时间戳、尾包及通话重叠，并逐帧对比合成视频与输出 MP4。运行演练需要 Linux、Go、Python 3、FFmpeg、iproute2、curl、ripgrep 和可用的 sudo/unshare。

首次运行源码测试也请避免接入真实门禁网络；随附用例只使用回环对端。

## 排障

| 现象 | 检查 |
|---|---|
| `resident address has no local interface` | 门禁 SIP 地址是否已经设到 NAS 独立口；容器是否为 host 模式 |
| `bind: cannot assign requested address` | HTTP 家庭地址、门禁地址是否属于本机；不要仍使用文档保留地址 |
| `address already in use` | SIP/HTTP/发现端口是否被其他容器或软件使用；不要启动两份服务 |
| 权限拒绝 | 容器 UID/GID、DSM ACL、配置可读及 data 可写；不可通过特权模式绕过 |
| 网页 401 | 令牌是否正确，HA secrets 是否保留 `Bearer ` 前缀；修改令牌后重启 |
| 服务在线但没有来电 | DATA 接线、独立口、掩码、发现 UDP 8400/8420、防火墙、组播、SIP 用户与本户身份、门口机允许列表 |
| 有来电无视频 | 门口机是否提供 H.264、RTP 范围、帧/时间戳是否有效；短通话可能没有可解码帧 |
| HTTP 502 | 看 `native_control` 的步骤和 SIP 回执；结果可能未知，不连续重试 |
| 开门受理但未接梯 | 本户楼层授权与入口梯控联动分别核对；此实现不保证不同楼宇的接梯方式一致 |
| HA 没有通知 | 先看 last_call 实体是否变化，再看自动化轨迹，最后核对手机服务和锁屏收件 |

Container Manager 查看项目日志；CLI 为 `docker compose logs --tail=100 doorlink`。不要在公开 issue 中原样粘贴包含个人参数的日志。

## 升级

1. 等待当前通话结束，保存现有 `config/`、`data/` 和旧镜像/程序。备份必须只留在自己的私有存储。
2. 下载新包，核对 `SHA256SUMS`。将旧镜像打一个回退标签再导入新镜像，不覆盖自己的配置与令牌。
3. 使用候选镜像或二进制运行 `-check`；通过后停止旧进程，启动新版本。
4. 检查网页、HA、录像列表、实际来电和现场动作；重启后的在线检查不能替代这些功能验收。

回退时停止新版本，恢复旧镜像标签/二进制；恢复对应配置时保留后来的个人修改。当前归档由独立目录中的 `meta.json` 与 `video.mp4` 组成；升级前保留副本。不要在服务写录像时移动或清理目录。

## 已验证和待现场验证

0.1.0 发布前在 Linux x86_64 完成 Go 校验/竞态测试、SIP 与合成视频逐帧演练、Docker 非 root/只读/无 capabilities 启动和鉴权验证、桌面/手机宽度的浏览器录像播放与控制确认。HA package 在 Home Assistant 2026.11.3 的隔离容器中通过：状态实体、来电去重、短通话、三类控制和 HTTP 502 的站内失败提示。所有设备与通知接收者均为模拟对象。

发行验证记录见 GitHub Actions 和 Release 说明。通用软件验证使用 Linux x86_64、模拟门口机和合成视频；不会替邻居配置真实门禁，也不证明所有 DNAKE V3 固件兼容。首次安装需完成[群晖说明中的现场清单](synology.md#5-接入-ha-与现场验收)，特别是自动动作、不同入口接梯、手机锁屏和 NAS 重启后的网络设置。
