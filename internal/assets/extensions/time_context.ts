// @version 1.0.0
/**
 * 时间感知插件（time_context）—— 按间隔把「当前时间」注入模型上下文。
 *
 * 为什么做成插件：时间会逐分钟变化，写进 system / 历史 / 本轮 turn 都会让
 * 前缀缓存断崖（历史上正因此踩过坑）。本插件只往 volatile 层（本轮 turn 之后
 * 的 user 消息，不进会话历史）追加一行，且「间隔没到就返回空串」——间隔内
 * volatile 逐字节稳定，连续命中缓存；到期才注入一次新时间。
 *
 * 默认禁用（随二进制释放后需手动开启）：
 *   /plugins enable time_context          或 /enable_plugin time_context.ts
 * 配置间隔（分钟，默认 60）：
 *   /time_context 30     设置间隔
 *   /time_context        查看状态
 * 也可直接改配置文件 ~/.mizar/time-context.json：
 *   {"interval_minutes": 60}
 */

const DEFAULT_INTERVAL_MINUTES = 60;

interface TimeState {
  interval_minutes?: number;
  last_inject_unix?: number;
}

// ── 路径 / 配置 ───────────────────────────────

function mizarDir(): string {
  let h = "";
  try { h = env("MIZAR_HOME") || env("HOME") || env("USERPROFILE") || ""; } catch (e) { /* env 不可用则降级 */ }
  const home = (h || ".").replace(/\/+$/, "");
  let prof = "";
  try { prof = env("MIZAR_PROFILE") || ""; } catch (e) { prof = ""; }
  prof = prof.replace(/[^A-Za-z0-9._-]/g, "");
  return prof && prof !== "." && prof !== ".."
    ? home + "/.mizar/profiles/" + prof
    : home + "/.mizar";
}
function configFile(): string {
  return mizarDir() + "/time-context.json";
}

function loadState(): { intervalMinutes: number; lastInjectUnix: number } {
  let raw = "";
  try { raw = fs_read(configFile()); } catch (e) { /* 首次没有配置文件 */ }
  let obj: TimeState = {};
  if (raw) {
    try { obj = JSON.parse(raw) as TimeState; } catch (e) { obj = {}; }
  }
  let iv = Number(obj.interval_minutes || 0);
  if (!(iv > 0)) iv = DEFAULT_INTERVAL_MINUTES;
  const last = Number(obj.last_inject_unix || 0);
  return { intervalMinutes: iv, lastInjectUnix: last > 0 ? last : 0 };
}

function saveState(intervalMinutes: number, lastInjectUnix: number): void {
  fs_write(configFile(), JSON.stringify({
    interval_minutes: intervalMinutes,
    last_inject_unix: lastInjectUnix,
  }, null, 2) + "\n");
}

// ── 时间格式化（本地时区） ───────────────────

const WEEKDAY = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

function pad2(n: number): string {
  return (n < 10 ? "0" : "") + n;
}

/** 把 unix 秒渲染成本地时间：2026-12-20 15:04 周六 */
function formatLocal(unix: number): string {
  const d = new Date(unix * 1000);
  return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()) +
    " " + pad2(d.getHours()) + ":" + pad2(d.getMinutes()) + " " + WEEKDAY[d.getDay()];
}

// ── 动态上下文（每次 Run 构建 volatile 层时调用） ──

/**
 * 按间隔注入当前时间：距上次注入不足 interval 分钟时返回空串（本轮不注入）。
 * 首次调用（无记录）立即注入一次，之后按间隔刷新。
 */
export function prompt_time_context(): string {
  const st = loadState();
  const now = time_unix();
  const intervalSec = st.intervalMinutes * 60;
  if (st.lastInjectUnix > 0 && now - st.lastInjectUnix < intervalSec) {
    return "";
  }
  saveState(st.intervalMinutes, now);
  return "【当前时间】" + formatLocal(now) + "（本地时区，每 " + st.intervalMinutes + " 分钟刷新）";
}

// ── 斜杠命令 ──────────────────────────────────

/**
 * 查看或设置时间感知间隔。
 * 用法: /time_context 查看状态 ｜ /time_context <分钟> 设置间隔（如 /time_context 30）
 */
export function command_time_context(args: string): string {
  const st = loadState();
  const arg = (args || "").trim();

  if (arg === "") {
    let sb = "时间感知（time_context）\n";
    sb += "  状态: 已启用（/plugins disable time_context 可关闭）\n";
    sb += "  间隔: " + st.intervalMinutes + " 分钟\n";
    if (st.lastInjectUnix > 0) {
      const next = st.lastInjectUnix + st.intervalMinutes * 60;
      sb += "  上次注入: " + formatLocal(st.lastInjectUnix) + "\n";
      sb += "  下次注入: " + formatLocal(next) + "\n";
    } else {
      sb += "  上次注入: 还没注入过（下一轮立即注入一次）\n";
    }
    sb += "  配置: " + configFile() + "\n";
    sb += "用法: /time_context <分钟>  设置间隔（默认 " + DEFAULT_INTERVAL_MINUTES + " 分钟）";
    return sb;
  }

  const iv = Number(arg);
  if (!(iv >= 1) || Math.floor(iv) !== iv) {
    return "用法: /time_context ｜ /time_context <分钟，≥1 的整数>\n当前间隔: " + st.intervalMinutes + " 分钟";
  }
  // 改间隔时清掉上次注入时间：下一轮立刻按新间隔注入一次
  saveState(iv, 0);
  return "✅ 时间感知间隔已设为 " + iv + " 分钟（下一轮立即注入一次当前时间，之后每 " + iv + " 分钟刷新）";
}
