# Home Assistant 接入

推荐使用本仓库的 YAML package，依赖 HA 内置的 REST、Template、Script、Automation 和 Persistent Notification。DoorLink 运行在群晖，HA 可以运行在同一 NAS 或其他主机，通过家庭网连接，无需接触门禁网口。

## 导入

1. 在 HA `configuration.yaml` 中合并（已有 `homeassistant:` 时不要重复声明）：

   ```yaml
   homeassistant:
     packages: !include_dir_named packages
   ```

2. 将 [doorlink.yaml](../home-assistant/doorlink.yaml) 放到 HA 的 `packages/doorlink.yaml`。
3. 参考 [secrets.example.yaml](../home-assistant/secrets.example.yaml)，将四个键合并到 HA `secrets.yaml`：两条家庭网 URL、`Bearer ` 加访问令牌、真实入口 SIP 身份。保留 `Bearer` 后面的空格。也可使用受信任 HTTPS 反向代理的 URL。
4. 执行 HA 配置检查，成功后重启 HA。确认以下实体和脚本出现；若名称被已有集成占用，以实体注册表中的实际 ID 为准，并同步调整包内引用。

| 入口 | 用途 |
|---|---|
| `sensor.doorlink_last_call` | 最近来电 ID；属性带当前通话、最近来电、发现状态 |
| `binary_sensor.doorlink_online` | API 可读且发现监听就绪 |
| `binary_sensor.doorlink_ringing` | 正在通话 |
| `script.doorlink_unlock` | 打开 secrets 中指定的入口 |
| `script.doorlink_elevator_down` | 本户楼层授权后呼梯下行 |
| `script.doorlink_hangup` | 挂断所观察到的当前通话 |

将 [dashboard.yaml](../home-assistant/dashboard.yaml) 粘贴为手动卡片，保留开门/呼梯确认。脚本检查 HTTP 状态并在未确认时报告错误；不能把脚本调用成功等同实际开锁。

## 手机通知

默认仅创建 HA 站内通知。若要锁屏提醒，在 HA Companion App 注册手机后，将下面动作追加到 package 的 `automation[0].actions`，把服务名替换成自己的设备：

```yaml
- action: notify.mobile_app_your_phone
  data:
    title: 门禁来电
    message: 有人呼叫本户，请打开 Home Assistant 查看。
    data:
      url: /lovelace/doorlink
```

`/lovelace/doorlink` 需替换成自己实际建立的看板路径。不要照抄别人的手机注册 ID。手机推送是否成功，要在手机锁屏、移动网络场景实际验证；本项目不内置云推送账号。

每 2 秒轮询一次状态，通过最近来电 ID 去重，因此正常短通话结束后仍可提示。HA 重启或从不可用恢复时不补发旧通知；离线期间的多次来电不会逐条补推。完整记录仍保存在 DoorLink。前一次请求超时不会触发自动开门重试。

## 多入口、录像和视频

为其他入口复制 `doorlink_unlock` 脚本并换成自己的 `station` 值（必须在程序允许列表中）。入口名称仅用于显示，不会改变设备身份或楼层。

历史视频从 DoorLink 网页查看和下载，可在 HA 看板加 URL 按钮指向网页。访问令牌不要放进 URL；网页要求单独输入令牌，页面关闭即清除。此版不在 HA 中自动创建摄像头或将录像复制到 HA 媒体库。

实时 RTSP 不经过 DoorLink。如果额外需要 HA Generic Camera，必须另外处理受限路由或专用 RTSP 代理、认证及网络隔离；不要为了直播把家庭网和门禁网桥接。该拓展不属于开箱安装条件。

官方参考：[RESTful sensor](https://www.home-assistant.io/integrations/sensor.rest/)、[RESTful command](https://www.home-assistant.io/integrations/rest_command/)、[Packages](https://www.home-assistant.io/docs/configuration/packages/)。
