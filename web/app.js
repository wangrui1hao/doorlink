"use strict";
const $ = id => document.getElementById(id);
let token = "", config, active, timer, videoURL, archiveJSON = "", busy = false, generation = 0;
async function api(path, options = {}) {
  const response = await fetch(path, {...options, headers: {...options.headers, Authorization: `Bearer ${token}`}, cache: "no-store"});
  if (!response.ok) throw new Error(response.status === 401 ? "令牌无效，请重新连接。" : await response.text());
  return response;
}
function message(text) { $("message").textContent = text; }
function clearVideo() {
  $("player").pause(); $("player").removeAttribute("src"); $("player").load(); $("player").hidden = true;
  $("download").hidden = true; $("download").removeAttribute("href");
  if (videoURL) URL.revokeObjectURL(videoURL);
  videoURL = undefined;
}
$("login").addEventListener("submit", async event => {
  event.preventDefault(); token = $("token").value.trim(); generation++;
  try {
    config = await (await api("/config")).json();
    $("token").value = ""; $("login").hidden = true; $("dashboard").hidden = false; message("");
    $("doors").replaceChildren();
    for (const station of config.stations) {
      const button = document.createElement("button"); button.textContent = `打开 ${station.name || station.sip}`;
      button.addEventListener("click", () => control("unlock", station.sip)); $("doors").append(button);
    }
    await refresh();
  } catch (error) { token = ""; message(error.message); }
});
$("logout").addEventListener("click", () => {
  generation++; clearTimeout(timer); token = ""; active = null; config = undefined; archiveJSON = "";
  clearVideo(); $("recordings").replaceChildren(); $("doors").replaceChildren();
  $("dashboard").hidden = true; $("login").hidden = false; message("");
});
async function refresh() {
  const current = generation;
  try {
    const status = await (await api("/status")).json();
    const records = await (await api("/recordings")).json();
    if (current !== generation) return;
    active = status.active_call;
    $("status").textContent = `服务在线 · 本地发现${status.discovery.listening ? "就绪" : "未就绪"} · 自动开门${status.automatic_unlock ? "开启" : "关闭"}`;
    $("ring").textContent = active ? `正在来电：${config.stations.find(s => s.sip === active.from)?.name || active.from}` : "暂无来电";
    $("storage").textContent = status.recording_enabled ? "来电结束后保存；达到配置的保留条数后自动清理最旧记录。" : "未启用持久化录像。";
    document.querySelectorAll("#doors button, #elevator").forEach(b => b.disabled = busy || !status.control_backend_configured);
    $("hangup").disabled = busy || !active;
    const serialized = JSON.stringify(records);
    if (serialized !== archiveJSON) {
      archiveJSON = serialized; $("recordings").replaceChildren();
      if (!records.length) $("recordings").textContent = "还没有来电记录。";
      for (const record of records) {
        const row = document.createElement("div"); row.className = "recording";
        const label = document.createElement("span");
        label.textContent = `${new Date(record.started_at).toLocaleString("zh-CN")} · ${config.stations.find(s => s.sip === record.from)?.name || record.from}`;
        row.append(label);
        if (record.video) {
          const button = document.createElement("button"); button.className = "secondary"; button.textContent = "查看录像";
          button.addEventListener("click", async () => {
            const viewer = generation;
            try {
              const blob = await (await api(`/recordings/${record.id}`)).blob();
              if (viewer !== generation) return;
              clearVideo(); videoURL = URL.createObjectURL(blob);
              $("player").src = videoURL; $("player").hidden = false;
              $("download").href = videoURL; $("download").download = `${record.id}.mp4`; $("download").hidden = false;
            } catch (error) { message(error.message); }
          }); row.append(button);
        } else { const note = document.createElement("span"); note.textContent = "无可用视频"; row.append(note); }
        $("recordings").append(row);
      }
    }
  } catch (error) { if (current === generation) { $("status").textContent = "连接异常"; message(error.message); } }
  finally { if (token && current === generation) timer = setTimeout(refresh, 2000); }
}
async function control(event, target) {
  if (busy || !confirm(event === "unlock" ? "确认打开此入口？" : event === "appoint" ? "确认呼叫电梯下行？" : "确认挂断当前来电？")) return;
  busy = true; document.querySelectorAll("#doors button, #elevator, #hangup").forEach(b => b.disabled = true);
  const form = new URLSearchParams({event, from: config.sip, family: config.family});
  if (target) form.set("to", target);
  if (event === "appoint") form.set("direct", "2");
  if (event === "bye" && active) form.set("call_id", active.call_id);
  try { await api("/", {method: "POST", body: form}); message("请求已受理，请核对现场结果。"); }
  catch (error) { message(`操作未确认：${error.message} 请先检查状态，不要连续重试。`); }
  finally { busy = false; }
}
$("elevator").addEventListener("click", () => control("appoint"));
$("hangup").addEventListener("click", () => control("bye"));
