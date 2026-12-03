# DoorLink

面向 Linux x86_64 与群晖 Container Manager 的本地门禁服务。实现狄耐克（DNAKE）V3 的本户发现、SIP 来电、开门、梯控和来电录像，可接入 Home Assistant，也有独立网页。

**适用范围：支持本地发现和直接 SIP 控制的 DNAKE V3 楼宇系统。** 不要求原中心在线；不同楼宇的设备身份、接线及梯控联动仍需现场核对。并非所有狄耐克机型或其他品牌都兼容。不提供双向语音对讲、中心注册或浏览器实时视频。

## 安装入口

- **群晖 DS1621+ / DSM 7.x（含 DSM 7.4）**：[从接线到启动](docs/synology.md)。使用 `linux/amd64` 镜像和一个独立门禁网口。
- **已有 Home Assistant**：[导入配置与来电通知](docs/home-assistant.md)。使用 HA 内置 REST、模板和脚本功能，无需闭源门禁组件。
- **其他 x86_64 Linux**：[原生运行与容器安装](docs/linux.md)。
- **发行包**：[Releases](https://github.com/wangrui1hao/doorlink/releases)。提供可执行文件及容器镜像离线包；源码也可自行构建。

## 包含什么

| 功能 | 行为 |
|---|---|
| 来电 | 只回应已配置门口机对本户的发现；接收 SIP 来电和 H.264 视频 |
| 手动开门 | 只向配置中的入口发出请求；网页和 HA 看板均有确认步骤 |
| 呼叫电梯 | 依次执行本户楼层授权、加入、下行呼梯；失败或超时立即停止 |
| 自动开门 | **默认关闭**；明确配置 `auto` 后才启用 |
| 来电录像 | 原视频直接封装 MP4；默认保留最近 50 通记录，支持网页回放、下载及重启后保留 |
| HA 接入 | 来电与在线实体、开门/呼梯/挂断脚本、通知示例和看板 |
| 隐私 | 无遥测；配置、访问令牌、录像和日志不进入源码仓库 |

启动前需填写自己的门禁地址、SIP 身份、楼层和家庭网 IP。`station.example.json` 全部使用虚构身份及文档保留地址，不能直接连接真实门禁。自动检测这些信息不属于本程序功能。

## 使用及维护

- [配置字段与运行行为](docs/configuration.md)
- [HTTP API](docs/api.md)
- [验证、排障、升级与恢复](docs/operations.md)
- [发布脱敏与贡献约定](docs/privacy.md)

本地开发要求 `go.mod` 指定的 Go 版本；视频演练另需 Python 3、FFmpeg、iproute2、curl、ripgrep 和 sudo/unshare。

```sh
go mod verify
go vet ./...
go test -race ./...
./scripts/rehearse.sh
```

演练在只有回环网卡的网络命名空间内运行，使用合成视频和模拟门口机。现场验收需分别确认来电、门实际打开、电梯到站、视频和手机收件。**HTTP 成功或 SIP 2xx 仅表示请求得到受理，不证明物理动作完成。**

代码采用 [MIT License](LICENSE)；协议参考和依赖许可见 [third_party](third_party/README.md)。这是社区实现，与设备厂商无隶属关系。
