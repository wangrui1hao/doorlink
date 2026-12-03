# HTTP API

默认配置下，所有数据与控制接口需要 `Authorization: Bearer <access.token 内容>`。只有网页及其静态资源允许匿名加载；网页不包含住户数据。无 CORS 开放，不支持 URL 中的令牌。只监听配置指定的家庭网地址。

| 方法与路径 | 行为 |
|---|---|
| `GET /status` | 在线、发现计数、控制是否配置、当前通话、最近来电、自动开门和持久化开关 |
| `GET /config` | 设备与门口机列表，不包含令牌、文件路径或 HA 凭据 |
| `GET /recordings` | 最新在前的来电列表，包含 `id/from/started_at/video/frames` |
| `GET /recordings/<id>` | 对应 MP4，支持 HTTP Range；不存在/无视频返回 404 |
| `POST /control` | JSON 控制接口，见下表 |
| `GET /playback/mp4`、`/playback/mp4/info` | 最新完成录像与元数据；下一通开始或重启后可能为空 |
| `GET /playback`、`/playback/info` | 兼容 H.264 Annex B 回退接口 |
| `POST /` | 兼容原有 URL-encoded form，要求本户 `from/family`；网页也使用该接口 |

`POST /control` 内容类型为 `application/json`：

```json
{"event":"unlock","station":"10019901@198.51.100.1:5060"}
```

- `unlock`：必须给出配置中的完整门口机 `station`。
- `appoint`：省略 station，调用本户的下行电梯链。
- `bye`：可带当前 `call_id`，避免挂断后续另一通电话；客户端应携带它。

控制只使用配置内本户参数，拒绝外来楼层、身份或未知字段。请求最大 8192 字节；无鉴权 401，非法输入 400，无对应通话 409，未启用控制 503，设备拒绝/结果未知 502。受理返回 200 与 `accepted: true` 或 `ok: true`。失败可能发生在前一步已经受理之后，**不应自动重放整条控制链**。

`online: true` 表示程序正在提供接口；`control_backend_configured` 表示存在控制配置；`discovery.listening` 表示监听已建立。以上均不证明门口机在线、门锁动作或电梯到站。
