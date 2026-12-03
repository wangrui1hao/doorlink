# 配置

程序启动时读取一个 JSON 文件，拒绝未知字段与尾随 JSON。修改后需要重启。`-check` 只验证配置与令牌可读性，不检查网口、端口占用、存储可写性或真实设备兼容性。

| 字段 | 含义 |
|---|---|
| `http_listen` | 家庭网 IPv4 和端口，必须是本机的明确地址；禁止全地址监听和绑定门禁 SIP 地址 |
| `access_token_file` | 网页/API 访问令牌文件，至少 32 字符，建议随机 32 字节生成的 64 位十六进制串 |
| `data_dir` | 来电记录目录；容器使用 `/data`。不填则不保存历史记录，最新完成录像仅在内存中 |
| `keep_recordings` | 保留通话条数，默认 50，上限 1000；无视频通话也占一条，超出后自动删除最旧记录及视频 |
| `device.brand` / `protocol` | 固定 `dnake` / `3` |
| `device.sip` | 本户 `用户@门禁IPv4:端口`，门禁 IP 必须配置在本机网口上 |
| `device.family` | 本户户号参数，字符串；不要直接套用示例 |
| `device.stations` | 已授权门口机列表，每项 `sip` 必填、`name` 可选；不允许重复 IP 或本机 IP |
| `device.stations[].rtsp_url` | 可选的门口机 RTSP 地址，仅保留供兼容客户端读取；本服务不代理或转码直播 |
| `floor` | 本户楼层参数，字符串，启用控制时接受 0–999；不是访客当前所在入口楼层 |
| `dnake_control.station` | 室内主动呼梯所用门口机，必须属于上面列表 |
| `dnake_control.build` / `unit` / `elevator` | 楼宇控制参数，前两项 0–999，电梯参数 0–99；从本人设备配置核实 |

删除整个 `dnake_control` 可只测试来电/录像，所有控制请求会被拒绝。

## 自动动作：明确启用后才执行

完成手动与现场验收后，如确实希望每次来电自动开门，可添加：

```json
"auto": {
  "unlock_after_seconds": 5,
  "hangup_after_unlock_seconds": 3,
  "elevator_after_unlock": false
}
```

这会在来电确认后等待 5 秒开门，受理后等 3 秒挂断。两个时间范围均为 1–9 秒；提前挂断取消尚未执行的自动动作。`auto` 需要同时配置 `dnake_control`。**开启此项即表示允许配置内门口机呼叫本户时自动开门，不能当作普通录像开关。**

`elevator_after_unlock: true` 还会向实际来电入口发送本户楼层的 `permit`。手动开该入口也使用此联动。它依赖门口机已有的门禁/梯控联动，不单独发“到访客入口接人”的呼梯指令，接梯效果必须逐入口现场验证。删除 `auto` 即关闭所有来电自动动作及这一开门附带授权。

手动“电梯下行”始终走本户楼层 `permit → join → appoint(direct=2)`；每步等待 SIP 2xx，超时或失败立即停止，不自动重试整条链。设备业务 `resultCode` 会记录到日志，但其含义随现场而异，不能凭数字推定物理成功。

## 录像边界

接收 H.264 视频，按 RTP 原时间戳直接封装 MP4；不录音、不重新编码。每通接收缓存有 32 MiB 上限，默认 50 条记录应为磁盘预留至少数 GB。通话最长约 35 秒，提前挂断则更短；BYE 后最多保留 100 ms 接收尾包。

无完整帧或时间戳异常时保留“无可用视频”来电记录，不伪造固定时长。兼容接口 `/playback` 可提供最新 H.264 回退数据；历史归档仅保留有效 MP4。全秒命名冲突的兼容录像可能被省略，独立归档使用独立通话目录。

## 可选旧式 HA 回调

推荐使用随附 HA REST 配置，不需要下列字段。仅当已有兼容 `/api/doorlink/<entry>` 回调的客户端时，才整体配置：

```json
"ha_peer": "192.0.2.20",
"callback_url": "https://192.0.2.20/api/doorlink/YOUR_ENTRY_ID",
"token_file": "/config/ha.token"
```

回调必须是该固定 HA IPv4、可信 HTTPS 和指定路径；仅回环测试允许 HTTP。系统 CA 包含于镜像，自签 CA 需按自己的信任体系额外挂载 CA bundle 并设置 `SSL_CERT_FILE`。不支持跳过证书验证。

`token_file` 是发向 HA 的凭据；`access_token_file` 是访问 DoorLink 的凭据，两者不同。启用 `access_token_file` 时所有 API 都要求 Bearer 令牌，旧客户端也必须能携带它。未设置访问令牌的兼容模式只允许 `ha_peer` 源 IP，不开放网页。仓库不附送任何第三方闭源 HA 组件。
