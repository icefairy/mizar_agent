// @version 1.1.0
/**
 * A2A —— 局域网 P2P 智能体协作（自发现 + 消息 + 状态栏）
 *
 * 无中心：每个 mizar 实例监听 UDP 7801（组播 239.255.42.99 + 广播 255.255.255.255）。
 * 发现：启动时广播一轮 hello（探测，收到会回 hello）；之后靠**心跳 beat**
 * （默认 15 秒一次，单向、不要求回复）维持在线状态。想立刻重探用 /a2a discover。
 * 跨网段 / 跨 NAT（组播和广播都出不去）：在 a2a.json 的 "peers" 里配静态地址
 * （/a2a peer add 10.1.11.194:7801），hello/beat 除了组播广播还会**单播**给它；
 * 收到对方的包时用**包的源地址**回单播（NAT 打洞回来的那条路，不能按名片端口）。
 * 消息走同一通道，按 to 过滤。
 *
 * 安全约定：**收到消息只进 inbox + 状态栏计数 + 主动提示用户（notify_user），
 * 绝不自动注入模型上下文**。用户必须主动 /a2a read <序号> 查看，自己决定怎么处理。
 *
 * 身份：name（用户可改，默认 profile 名）+ role + 项目列表（用户自定义 id）。
 * 项目不依赖文件夹名 —— 同一个项目在不同人机器上的目录不同，靠 id 对齐。
 *
 * 命令：
 *   /a2a                        状态总览
 *   /a2a peers                  列出 peer（不按项目限制）
 *   /a2a inbox                  收件箱
 *   /a2a read <序号|id>         看一条消息（标已读）
 *   /a2a send <to> <text>       发消息  to: <name> | * | #<项目id> | @
 *   /a2a project [add|use|del]  项目管理
 *   /a2a name <name>            改名字
 *   /a2a role <role>            改角色
 *   /a2a heartbeat [秒|off]     心跳间隔（默认 15s）
 *   /a2a discover               主动探测一轮
 *   /a2a peer add <ip:port>     加静态 peer 地址（跨网段时组播到不了，靠单播）
 *   /a2a clear                  清空收件箱
 */

const DEFAULT_PORT = 7801;
const DEFAULT_GROUP = "239.255.42.99";
const DEFAULT_HEARTBEAT_SEC = 15; // 心跳间隔（秒）；0 = 关闭心跳
const PEER_FORGET_SEC = 180; // 超过这个时间没再见到 hello/beat → 从表里删掉
const MAX_INBOX = 200;
const MAX_SEEN = 500;

interface Project {
  id: string;
  name: string;
  branch?: string;
}

interface PeerInfo {
  name: string;
  role: string;
  projects: Project[];
  instance: string;
  addr: string;
  seen: number; // unix 秒
}

interface Msg {
  id: string;
  from: string;
  fromRole: string;
  to: string;
  project: string;
  body: string;
  ts: number;
  read: boolean;
}

interface A2AState {
  name: string;
  role: string;
  port: number;
  group: string;
  secret: string;
  heartbeat_sec?: number; // 心跳间隔（秒）；0 = 关闭；缺省 = DEFAULT_HEARTBEAT_SEC
  peers: string[]; // 静态 peer 地址（"ip:port"）——跨网段时组播广播到不了，靠它单播捎带
  projects: Project[];
  current: string;
  inbox: Msg[];
}

// ── 路径 ──────────────────────────────────────

function mizarDir(): string {
  let h = "";
  try { h = env("MIZAR_HOME") || env("HOME") || env("USERPROFILE") || ""; } catch (e) { /* ignore */ }
  const home = (h || ".").replace(/\/+$/, "");
  let prof = "";
  try { prof = env("MIZAR_PROFILE") || ""; } catch (e) { prof = ""; }
  prof = prof.replace(/[^A-Za-z0-9._-]/g, "");
  return prof && prof !== "." && prof !== ".."
    ? home + "/.mizar/profiles/" + prof
    : home + "/.mizar";
}

function statePath(): string {
  return mizarDir() + "/a2a.json";
}

// ── 状态（进程内缓存 + 落盘） ──────────────────

let st: A2AState | null = null;

function loadState(): A2AState {
  if (st) return st;
  let raw = "";
  try { raw = fs_read(statePath()); } catch (e) { /* 首次没有文件 */ }
  let o: any = {};
  if (raw) { try { o = JSON.parse(raw); } catch (e) { o = {}; } }
  let prof = "";
  try { prof = env("MIZAR_PROFILE") || ""; } catch (e) { prof = ""; }
  const port = Number(o.port);
  const hb = o.heartbeat_sec === undefined || o.heartbeat_sec === null ? DEFAULT_HEARTBEAT_SEC : Number(o.heartbeat_sec);
  st = {
    name: String(o.name || prof || "default"),
    role: String(o.role || ""),
    port: port > 0 ? port : DEFAULT_PORT,
    group: String(o.group || DEFAULT_GROUP),
    secret: String(o.secret || ""),
    heartbeat_sec: isFinite(hb) && hb >= 0 ? Math.floor(hb) : DEFAULT_HEARTBEAT_SEC,
    peers: (Array.isArray(o.peers) ? o.peers : []).map(function (x: any) { return String(x || "").trim(); })
      .filter(function (x: string) { return x.length > 0; }),
    projects: Array.isArray(o.projects) ? o.projects : [],
    current: String(o.current || ""),
    inbox: Array.isArray(o.inbox) ? o.inbox : [],
  };
  return st;
}

function saveState(): void {
  if (!st) return;
  try {
    fs_write(statePath(), JSON.stringify(st, null, 2) + "\n");
  } catch (e) {
    try { log("a2a saveState: " + e); } catch (e2) { /* ignore */ }
  }
}

// ── 运行时（不落盘） ──────────────────────────

let udpSock = "";
let myInstance = "";
let heartbeatTimer = "";
const peers: Record<string, PeerInfo> = {};
const seen: Record<string, number> = {};
let seenOrder: string[] = [];

function seenId(id: string): boolean {
  if (seen[id]) return true;
  seen[id] = time_unix();
  seenOrder.push(id);
  while (seenOrder.length > MAX_SEEN) {
    const old = seenOrder.shift();
    if (old) delete seen[old];
  }
  return false;
}

// ── 状态栏 ────────────────────────────────────

// peerTTL 判定「在线」的阈值：3 个心跳周期，至少 45 秒。
function peerTTL(): number {
  const hb = loadState().heartbeat_sec;
  const base = (hb === undefined ? DEFAULT_HEARTBEAT_SEC : hb);
  if (base <= 0) return PEER_FORGET_SEC;
  return Math.max(45, base * 3);
}

// peerCount 在线 peer 数（最近 peerTTL 秒内见过 hello/beat）。
function peerCount(): number {
  const now = time_unix();
  const ttl = peerTTL();
  let n = 0;
  const keys = Object.keys(peers);
  for (let i = 0; i < keys.length; i++) {
    if (now - peers[keys[i]].seen <= ttl) n++;
  }
  return n;
}

function knownCount(): number {
  return Object.keys(peers).length;
}

function unreadCount(): number {
  const s = loadState();
  let n = 0;
  for (let i = 0; i < s.inbox.length; i++) {
    if (!s.inbox[i].read) n++;
  }
  return n;
}

function updateStatusBar(): void {
  const text = "peer " + peerCount() + " msg " + unreadCount();
  try { status_bar("a2a", text); } catch (e) { /* status_bar 不可用时忽略 */ }
}

// ── 广播 / 发现 ────────────────────────────────

function myCard(): any {
  const s = loadState();
  const projs: any[] = [];
  for (let i = 0; i < s.projects.length; i++) {
    projs.push({ id: s.projects[i].id, name: s.projects[i].name });
  }
  return {
    name: s.name,
    role: s.role,
    instance: myInstance,
    port: s.port, // 对方据此把自己记成「地址 + 端口」，供单播回连
    projects: projs,
    ts: time_unix(),
  };
}

function sendUDP(addr: string, data: string): void {
  if (!udpSock) return;
  try { udp_send(udpSock, addr, data); } catch (e) { /* ignore */ }
}

// extraAddrs 组播/广播之外还要**单播**的对端地址：
//   1) 配置里的静态 peers（跨网段必需：组播/广播出不了本网段）
//   2) 从收到的 hello/beat 里学到的对方地址（对端不会再广播过来，靠这个维持）
// 注意去重（同一地址可能既是静态又被学到）。
function extraAddrs(): string[] {
  const s = loadState();
  const out: string[] = [];
  const seenAddr: Record<string, boolean> = {};
  function push(a: string): void {
    const v = String(a || "").trim();
    if (!v || seenAddr[v]) return;
    seenAddr[v] = true;
    out.push(v);
  }
  for (let i = 0; i < s.peers.length; i++) {
    push(s.peers[i].indexOf(":") > 0 ? s.peers[i] : s.peers[i] + ":" + s.port);
  }
  const keys = Object.keys(peers);
  for (let i = 0; i < keys.length; i++) {
    const a = peers[keys[i]].addr;
    if (a) push(a);
  }
  return out;
}

// sendAll 组播 + 广播 + 单播（静态 peers 与已学到的对端地址）。
function sendAll(data: string, skip?: string): void {
  const s = loadState();
  sendUDP(s.group + ":" + s.port, data);
  sendUDP("255.255.255.255:" + s.port, data);
  const ex = extraAddrs();
  for (let i = 0; i < ex.length; i++) {
    if (skip && ex[i] === skip) continue;
    sendUDP(ex[i], data);
  }
}

// broadcastHello(probe=true) 广播一次 hello。
// probe=true 表示「我在探测，收到请回我一条 hello」（启动 / /a2a discover 用）。
// 对方收到 probe 会回一条 probe=false 的 hello —— 只回一次，不会互相刷。
function broadcastHello(probe: boolean): void {
  const pkt = Object.assign({ t: "hello", id: uuid(), probe: probe }, myCard());
  sendAll(JSON.stringify(pkt));
}

// broadcastBeat 心跳：只带名片，不要求回复（收到不触发任何回包）。
function broadcastBeat(): void {
  const pkt = Object.assign({ t: "beat", id: uuid() }, myCard());
  sendAll(JSON.stringify(pkt));
}

// addrFrom 从收到的包里推出对方的单播地址：直接用包的**源地址**（ip:port）。
// 为什么不用名片里的 port：对端如果在本网段，源端口就是它的监听端口；
// 如果跨 NAT（如 WSL2），源地址是 NAT 映射出来的（IP+临时端口），而这条映射
// 是我们刚发出的包换来的「洞」——只有回这个地址才进得去。用名片 port 会打到宿主上丢掉。
function addrFrom(p: any, fromAddr: string): string {
  const v = String(fromAddr || "").trim();
  if (!v) return "";
  return v.indexOf(":") > 0 ? v : "";
}

// handleBeat 心跳：更新 peer 的 seen（未知节点也顺手收下名片，但不回包）。
function handleBeat(p: any, fromAddr: string): void {
  const name = String(p.name || "");
  const s = loadState();
  if (!name || name === s.name) return;
  const old = peers[name];
  if (!old) {
    handleHello(p, fromAddr);
    return;
  }
  old.seen = time_unix();
  const a = addrFrom(p, fromAddr);
  if (a) old.addr = a;
  if (p.role !== undefined) old.role = String(p.role || "");
  if (Array.isArray(p.projects)) {
    const projs: Project[] = [];
    for (let i = 0; i < p.projects.length; i++) {
      const x = p.projects[i] || {};
      if (x.id) projs.push({ id: String(x.id), name: String(x.name || "") });
    }
    old.projects = projs;
  }
  updateStatusBar();
}

function toMatches(to: string, s: A2AState): boolean {
  if (to === "*") return true;
  if (to === s.name) return true;
  if (to.charAt(0) === "#") {
    const pid = to.slice(1);
    for (let i = 0; i < s.projects.length; i++) {
      if (s.projects[i].id === pid) return true;
    }
    return false;
  }
  return false;
}

function handleHello(p: any, fromAddr?: string): void {
  const name = String(p.name || "");
  const s = loadState();
  if (!name || name === s.name) return;
  const isNew = !peers[name];
  const projs: Project[] = [];
  if (Array.isArray(p.projects)) {
    for (let i = 0; i < p.projects.length; i++) {
      const x = p.projects[i] || {};
      if (x.id) projs.push({ id: String(x.id), name: String(x.name || "") });
    }
  }
  peers[name] = {
    name: name,
    role: String(p.role || ""),
    projects: projs,
    instance: String(p.instance || ""),
    addr: addrFrom(p, fromAddr || ""),
    seen: time_unix(),
  };
  if (isNew) {
    try { log("a2a: 新 peer " + name + " (" + peers[name].role + ")"); } catch (e) { /* ignore */ }
    // 新 peer 第一次见 → 立刻广播一次自己的 hello，让对方也马上知道我们（只回一次，收敛）
    broadcastHello(false);
  }
  // 对方在探测（启动 / /a2a discover）→ 回一条 hello，让对方也拿到我们的名片。
  // 不设这个「回话」，重载后 peer 表为空时对方已经认识我们、不会再 hello 过来。
  if (p.probe === true) {
    broadcastHello(false);
  }
  updateStatusBar();
}

function handleMsg(p: any): void {
  const id = String(p.id || "");
  if (!id) return;
  if (seenId(id)) return;
  const s = loadState();
  const to = String(p.to || "");
  if (!toMatches(to, s)) return;
  const m: Msg = {
    id: id,
    from: String(p.from || ""),
    fromRole: String(p.role || ""),
    to: to,
    project: String(p.project || ""),
    body: String(p.body || ""),
    ts: Number(p.ts) || time_unix(),
    read: false,
  };
  s.inbox.push(m);
  while (s.inbox.length > MAX_INBOX) s.inbox.shift();
  saveState();
  updateStatusBar();
  // 主动提示用户（TUI toast / WebUI notice / IM 网关主渠道都会收到）。
  // 只提示「有新消息 + 怎么查看」，绝不把消息正文塞进模型上下文 —— 要不要
  // 处理由用户自己 /a2a read 之后决定。
  try {
    const brief = m.body.length > 40 ? m.body.slice(0, 40) + "…" : m.body;
    notify_user("📨 A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
      "（" + ago(m.ts) + "）：" + brief.replace(/\n/g, " ") +
      "  → /a2a read " + s.inbox.length);
  } catch (e) { /* notify_user 不可用时静默 */ }
  try { log("a2a: 收到消息 " + id.slice(0, 8) + " 来自 " + m.from + " → " + to); } catch (e) { /* ignore */ }
}

function onPacket(data: string, fromAddr: string): void {
  let p: any;
  try { p = JSON.parse(data); } catch (e) { return; }
  if (!p || typeof p !== "object") return;
  if (p.instance === myInstance) return; // 自己发的包（组播环回）
  const t = String(p.t || "");
  if (t === "hello") { handleHello(p, fromAddr); return; }
  if (t === "beat") { handleBeat(p, fromAddr); return; }
  if (t === "msg") { handleMsg(p); return; }
}

// prunePeers 清理太久没见到的 peer（不跑定时器，收到 hello 时顺带调一次）。
function prunePeers(): void {
  const now = time_unix();
  const keys = Object.keys(peers);
  for (let i = 0; i < keys.length; i++) {
    if (now - peers[keys[i]].seen > PEER_FORGET_SEC) {
      delete peers[keys[i]];
    }
  }
}

// discover 主动探测一轮：广播一次 hello，同网段节点收到后会回 hello。
function discover(): void {
  prunePeers();
  broadcastHello(true);
}

// startHeartbeat 启动/重启心跳定时器（间隔取 state.heartbeat_sec；0 = 关闭）。
function startHeartbeat(): void {
  if (heartbeatTimer) {
    try { clear_every(heartbeatTimer); } catch (e) { /* ignore */ }
    heartbeatTimer = "";
  }
  const hb = loadState().heartbeat_sec;
  const sec = hb === undefined ? DEFAULT_HEARTBEAT_SEC : hb;
  if (!(sec > 0)) return;
  heartbeatTimer = every(Math.max(1, Math.floor(sec)) * 1000, () => {
    broadcastBeat();
    prunePeers();
    updateStatusBar();
  });
}

// ── 生命周期 ──────────────────────────────────

export function plugin_init(): void {
  const s = loadState();
  myInstance = uuid();
  try {
    udpSock = udp_listen(s.group + ":" + s.port, onPacket);
  } catch (e) {
    try { log("a2a: udp_listen 失败: " + e); } catch (e2) { /* ignore */ }
  }
  broadcastHello(true); // 启动探测一轮（一次性；后续靠心跳维持在线）
  startHeartbeat();     // 心跳（默认 15s 一次，单向 beat，不要求回复）
  updateStatusBar();
  try {
    log("a2a 已启动: " + s.name + " @" + s.group + ":" + s.port);
  } catch (e) { /* ignore */ }
}

export function plugin_cleanup(): void {
  if (heartbeatTimer) {
    try { clear_every(heartbeatTimer); } catch (e) { /* ignore */ }
    heartbeatTimer = "";
  }
  if (udpSock) {
    try { udp_close(udpSock); } catch (e) { /* ignore */ }
    udpSock = "";
  }
  try { status_bar("a2a", ""); } catch (e) { /* ignore */ }
}

// ── 辅助 ──────────────────────────────────────

function ago(ts: number): string {
  const d = time_unix() - ts;
  if (d < 0) return "刚刚";
  if (d < 60) return d + " 秒前";
  if (d < 3600) return Math.floor(d / 60) + " 分钟前";
  if (d < 86400) return Math.floor(d / 3600) + " 小时前";
  return Math.floor(d / 86400) + " 天前";
}

function projLabel(projs: Project[]): string {
  if (!projs || projs.length === 0) return "—";
  const out: string[] = [];
  for (let i = 0; i < projs.length; i++) {
    out.push(projs[i].id + (projs[i].name ? "(" + projs[i].name + ")" : ""));
  }
  return out.join(", ");
}

// ── 命令实现 ──────────────────────────────────

function cmdHelp(): string {
  return [
    "A2A 局域网 P2P 协作（/a2a）",
    "  /a2a                          状态总览",
    "  /a2a peers                    列出 peer（不按项目限制）",
    "  /a2a discover                 主动探测一轮（广播 hello；启动时已自动探一次）",
    "  /a2a heartbeat [秒|off]       心跳间隔（默认 15s；0/off 关闭）",
    "  /a2a inbox                    收件箱",
    "  /a2a read <序号|id>           看一条消息（标已读，序号见 /a2a inbox）",
    "  /a2a send <to> <text>         发消息",
    "      to: <名字> | * (所有人) | #<项目id> | @ (当前项目)",
    "  /a2a project                  列出项目",
    "  /a2a project add <id> <name> [branch]   添加项目（id 自定义，不依赖目录名）",
    "  /a2a project use <id>         切换当前项目",
    "  /a2a project del <id>         删除项目",
    "  /a2a peer                     列出静态 peer 地址（跨网段单播用）",
    "  /a2a peer add <ip[:port]>     添加静态 peer 地址（组播到不了时靠单播）",
    "  /a2a peer del <ip[:port]>     删除静态 peer 地址",
    "  /a2a name <name>              设置本机名字",
    "  /a2a role <role>              设置角色（如 dev / jragent）",
    "  /a2a clear                    清空收件箱",
    "",
    "安全：收到消息只进 inbox + 状态栏计数 + 主动提示（toast/网关），不注入模型上下文。",
    "      想看就用 /a2a read <序号>，自己决定要不要交给 agent。",
  ].join("\n");
}

function cmdStatus(s: A2AState): string {
  const lines: string[] = [];
  lines.push("A2A 状态");
  lines.push("  我: " + s.name + (s.role ? " (" + s.role + ")" : "") +
    "  instance " + (myInstance ? myInstance.slice(0, 8) : "?"));
  lines.push("  监听: " + s.group + ":" + s.port + (udpSock ? "" : "  ⚠ 未启动"));
  let projLine = "  项目: ";
  if (s.projects.length === 0) {
    projLine += "（无）— 用 /a2a project add <id> <name> 添加";
  } else {
    const ps: string[] = [];
    for (let i = 0; i < s.projects.length; i++) {
      const p = s.projects[i];
      ps.push((p.id === s.current ? "[" : "") + p.id + (p.id === s.current ? "]" : "") +
        (p.name ? "=" + p.name : ""));
    }
    projLine += ps.join("  ");
  }
  lines.push(projLine);
  const hb = s.heartbeat_sec === undefined ? DEFAULT_HEARTBEAT_SEC : s.heartbeat_sec;
  lines.push("  peers: " + peerCount() + " 在线 / " + knownCount() + " 已知（在线阈值 " + peerTTL() + "s）");
  lines.push("  静态地址: " + (s.peers.length > 0 ? s.peers.join(", ") : "（无）— /a2a peer add <ip:port> 跨网段用"));
  lines.push("  心跳: " + (hb > 0 ? hb + " 秒一次（/a2a heartbeat <秒> 可改）" : "已关闭（/a2a heartbeat 15 开启）"));
  lines.push("  inbox: " + unreadCount() + " 未读 / " + s.inbox.length + " 条");
  lines.push("  配置: " + statePath());
  lines.push("  用法: /a2a help");
  return lines.join("\n");
}

function cmdPeers(s: A2AState): string {
  const keys = Object.keys(peers);
  if (keys.length === 0) {
    return "还没有发现任何 peer。\n" +
      "  试一下 /a2a discover 主动探测一轮（同网段其他 mizar 实例会回 hello）。\n" +
      "  跨网段（组播/广播出不去）时用 /a2a peer add <ip:port> 加静态地址，走单播。\n" +
      "  检查: /a2a 看监听状态；网段是否一致（组播 239.255.42.99）。";
  }
  keys.sort();
  const now = time_unix();
  const ttl = peerTTL();
  const lines: string[] = ["peers (" + peerCount() + " 在线 / " + keys.length + " 已知，在线阈值 " + ttl + "s):"];
  for (let i = 0; i < keys.length; i++) {
    const p = peers[keys[i]];
    const on = now - p.seen <= ttl;
    lines.push("  " + (on ? "●" : "○") + " " + p.name +
      (p.role ? " (" + p.role + ")" : "") +
      "  [" + projLabel(p.projects) + "]" +
      (p.addr ? "  " + p.addr : "") +
      "  " + (on ? ago(p.seen) : "离线 " + ago(p.seen)));
  }
  lines.push("  /a2a discover 重新探测一轮（广播 hello，同网段节点会回应）");
  return lines.join("\n");
}

function cmdInbox(s: A2AState, rest: string): string {
  const all = rest === "all" || rest === "-a";
  const lines: string[] = [];
  let shown = 0;
  const rows: string[] = [];
  for (let i = 0; i < s.inbox.length; i++) {
    const m = s.inbox[i];
    if (!all && m.read) continue;
    shown++;
    const body = m.body.length > 60 ? m.body.slice(0, 60) + "…" : m.body;
    rows.push("  " + (i + 1) + ". " + m.id.slice(0, 8) + "  " + m.from + " → " + m.to +
      (m.read ? "  [已读]" : "  [未读]") +
      "  " + ago(m.ts) + "\n      " + body.replace(/\n/g, " "));
  }
  lines.push("inbox: " + unreadCount() + " 未读 / " + s.inbox.length + " 条" +
    (all ? "" : "（只列未读，加 all 看全部）"));
  if (shown === 0) {
    lines.push("  （空）");
  } else {
    lines.push(rows.join("\n"));
  }
  lines.push("  /a2a read <序号|id> 看全文（序号就是上面的编号）；/a2a clear 清空");
  return lines.join("\n");
}

function cmdRead(s: A2AState, rest: string): string {
  const key = (rest || "").trim();
  if (!key) return "用法: /a2a read <序号>（序号用 /a2a inbox 列表里的编号，也支持 8 位 id 前缀）";
  let hit: Msg | null = null;
  if (/^[0-9]+$/.test(key)) {
    // 序号 = inbox 数组下标 + 1（与 /a2a inbox 显示的编号一致）
    const n = parseInt(key, 10);
    if (n >= 1 && n <= s.inbox.length) hit = s.inbox[n - 1];
    if (!hit) return "没有序号为 " + key + " 的消息（共 " + s.inbox.length + " 条，看 /a2a inbox all）";
  } else {
    for (let i = 0; i < s.inbox.length; i++) {
      if (s.inbox[i].id.indexOf(key) === 0) { hit = s.inbox[i]; break; }
    }
    if (!hit) return "没找到 id 为 " + key + " 的消息";
  }
  if (!hit.read) {
    hit.read = true;
    saveState();
    updateStatusBar();
  }
  const lines: string[] = [];
  lines.push("── 消息 " + hit.id.slice(0, 8) + " ──");
  lines.push("  来自: " + hit.from + (hit.fromRole ? " (" + hit.fromRole + ")" : ""));
  lines.push("  发送: " + hit.to + (hit.project ? "  项目 " + hit.project : ""));
  lines.push("  时间: " + ago(hit.ts));
  lines.push("");
  lines.push(hit.body);
  lines.push("");
  lines.push("（已标为已读。要不要把它交给 agent 由你决定——复制上面内容自己发。）");
  return lines.join("\n");
}

function cmdSend(s: A2AState, rest: string): string {
  const sp = rest.indexOf(" ");
  if (sp < 0) {
    return "用法: /a2a send <to> <text>\n  to: <名字> | * (所有人) | #<项目id> | @ (当前项目)";
  }
  const to0 = rest.slice(0, sp);
  const text = rest.slice(sp + 1).trim();
  if (!text) return "消息内容不能为空";
  let to = to0;
  let project = "";
  if (to === "@") {
    if (!s.current) return "还没设置当前项目（先 /a2a project use <id>）";
    to = "#" + s.current;
    project = s.current;
  } else if (to.charAt(0) === "#") {
    project = to.slice(1);
  }
  if (!udpSock) return "A2A 未启动（UDP 监听失败，看 /a2a 状态）";
  const pkt = {
    t: "msg",
    id: uuid(),
    from: s.name,
    role: s.role,
    instance: myInstance,
    to: to,
    project: project,
    body: text,
    ts: time_unix(),
  };
  const data = JSON.stringify(pkt);
  let sent = 0;
  const s2 = loadState();
  try { udp_send(udpSock, s2.group + ":" + s2.port, data); sent++; } catch (e) { /* ignore */ }
  try { udp_send(udpSock, "255.255.255.255:" + s2.port, data); sent++; } catch (e) { /* ignore */ }
  const ex = extraAddrs();
  for (let i = 0; i < ex.length; i++) {
    try { udp_send(udpSock, ex[i], data); sent++; } catch (e) { /* ignore */ }
  }
  if (sent === 0) return "发送失败（组播、广播和单播地址都没发出去）";
  return "✅ 已发送 → " + to + "（" + text.length + " 字）";
}

function cmdProject(s: A2AState, rest: string): string {
  const f = rest.split(/\s+/).filter((x) => x.length > 0);
  if (f.length === 0) {
    if (s.projects.length === 0) {
      return "还没有项目。\n  添加: /a2a project add <id> <name> [branch]\n  例: /a2a project add PA mizar main";
    }
    const lines: string[] = ["项目 (" + s.projects.length + "):"];
    for (let i = 0; i < s.projects.length; i++) {
      const p = s.projects[i];
      lines.push("  " + (p.id === s.current ? "* " : "  ") + p.id + "  " + p.name +
        (p.branch ? "  ⎇ " + p.branch : ""));
    }
    lines.push("  * = 当前项目（/a2a send @ ... 发给它）");
    return lines.join("\n");
  }
  const sub = f[0].toLowerCase();
  if (sub === "add") {
    if (f.length < 3) return "用法: /a2a project add <id> <name> [branch]";
    const id = f[1];
    for (let i = 0; i < s.projects.length; i++) {
      if (s.projects[i].id === id) return "项目 id 已存在: " + id + "（先 del 或换 id）";
    }
    const p: Project = { id: id, name: f[2] };
    if (f.length > 3) p.branch = f[3];
    s.projects.push(p);
    if (!s.current) s.current = id;
    saveState();
    return "✅ 已添加项目 " + id + " = " + p.name + (p.branch ? " (" + p.branch + ")" : "") +
      (s.current === id ? "（已设为当前）" : "");
  }
  if (sub === "use") {
    if (f.length < 2) return "用法: /a2a project use <id>";
    for (let i = 0; i < s.projects.length; i++) {
      if (s.projects[i].id === f[1]) {
        s.current = f[1];
        saveState();
        return "✅ 当前项目 → " + f[1] + " (" + s.projects[i].name + ")";
      }
    }
    return "没有这个项目: " + f[1];
  }
  if (sub === "del" || sub === "rm") {
    if (f.length < 2) return "用法: /a2a project del <id>";
    for (let i = 0; i < s.projects.length; i++) {
      if (s.projects[i].id === f[1]) {
        s.projects.splice(i, 1);
        if (s.current === f[1]) s.current = s.projects.length > 0 ? s.projects[0].id : "";
        saveState();
        return "✅ 已删除项目 " + f[1];
      }
    }
    return "没有这个项目: " + f[1];
  }
  return "未知子命令: " + sub + "（add | use | del）";
}

function cmdName(s: A2AState, rest: string): string {
  const v = rest.trim();
  if (!v) return "当前名字: " + s.name + "\n用法: /a2a name <新名字>";
  if (v.length > 32) return "名字太长（最多 32 字）";
  s.name = v;
  saveState();
  broadcastHello(true);
  return "✅ 名字已设为 " + v + "（已广播）";
}

function cmdRole(s: A2AState, rest: string): string {
  const v = rest.trim();
  if (!v) return "当前角色: " + (s.role || "（未设）") + "\n用法: /a2a role <角色，如 dev>";
  s.role = v;
  saveState();
  broadcastHello(true);
  return "✅ 角色已设为 " + v;
}

function cmdPeer(s: A2AState, rest: string): string {
  const f = rest.split(/\s+/).filter((x: string) => x.length > 0);
  if (f.length === 0) {
    const lines: string[] = ["静态 peer 地址（跨网段单播用，" + s.peers.length + " 个）:"];
    if (s.peers.length === 0) {
      lines.push("  （空）— 加一个: /a2a peer add 10.1.11.194:7801");
    } else {
      for (let i = 0; i < s.peers.length; i++) lines.push("  " + s.peers[i]);
    }
    const ks = Object.keys(peers);
    const learned: string[] = [];
    for (let i = 0; i < ks.length; i++) {
      if (peers[ks[i]].addr) learned.push(peers[ks[i]].name + " = " + peers[ks[i]].addr);
    }
    lines.push("自动学到的地址（" + learned.length + "）: " + (learned.length ? learned.join("  ") : "（无）"));
    lines.push("  /a2a peer add <ip[:port]> [更多...]   添加（可一次加多个，空格分隔）");
    lines.push("  /a2a peer del <ip[:port]>             删除");
    return lines.join("\n");
  }
  const sub = f[0].toLowerCase();
  if (sub === "add") {
    const args: string[] = f.slice(1);
    if (args.length === 0) return "用法: /a2a peer add <ip[:port]> [更多...]";
    const added: string[] = [];
    for (let i = 0; i < args.length; i++) {
      const a = args[i].indexOf(":") > 0 ? args[i] : args[i] + ":" + s.port;
      if (s.peers.indexOf(a) >= 0) continue;
      s.peers.push(a);
      added.push(a);
    }
    if (added.length === 0) return "这些地址已在列表里";
    saveState();
    broadcastHello(true);
    return "✅ 已添加 " + added.join(", ") + "（已发一轮 hello 探测）";
  }
  if (sub === "del" || sub === "rm") {
    const args: string[] = f.slice(1);
    if (args.length === 0) return "用法: /a2a peer del <ip[:port]>";
    const removed: string[] = [];
    for (let i = 0; i < args.length; i++) {
      const a = args[i].indexOf(":") > 0 ? args[i] : args[i] + ":" + s.port;
      const idx = s.peers.indexOf(a);
      if (idx >= 0) {
        s.peers.splice(idx, 1);
        removed.push(a);
      }
    }
    if (removed.length === 0) return "列表里没有这个地址";
    saveState();
    return "✅ 已删除 " + removed.join(", ");
  }
  return "未知子命令: " + sub + "（add | del）";
}

function cmdHeartbeat(s: A2AState, rest: string): string {
  const cur = s.heartbeat_sec === undefined ? DEFAULT_HEARTBEAT_SEC : s.heartbeat_sec;
  const v = rest.trim().toLowerCase();
  if (!v) {
    return "心跳间隔: " + (cur > 0 ? cur + " 秒" : "已关闭") +
      "\n用法: /a2a heartbeat <秒>（1~3600）｜ /a2a heartbeat off（关闭）";
  }
  if (v === "off" || v === "0") {
    s.heartbeat_sec = 0;
    saveState();
    startHeartbeat(); // 会清掉旧定时器
    return "✅ 心跳已关闭（仍可用 /a2a discover 手动探测）";
  }
  const n = Number(v);
  if (!isFinite(n) || n < 1 || n > 3600 || Math.floor(n) !== n) {
    return "用法: /a2a heartbeat <秒，1~3600 的整数> 或 off\n当前: " +
      (cur > 0 ? cur + " 秒" : "已关闭");
  }
  s.heartbeat_sec = n;
  saveState();
  startHeartbeat();
  return "✅ 心跳间隔已设为 " + n + " 秒（在线阈值 " + peerTTL() + " 秒）";
}

function cmdClear(s: A2AState): string {
  const n = s.inbox.length;
  s.inbox = [];
  saveState();
  updateStatusBar();
  return "✅ 已清空收件箱（" + n + " 条）";
}

// ── 主命令 ────────────────────────────────────

/**
 * A2A 局域网 P2P 协作（自发现 + 消息 + 状态栏）。用户主动查看，不自动注入模型上下文。
 * 用法: /a2a ｜ /a2a help 查看全部子命令
 * @timeout 30s
 * @complete peers discover heartbeat inbox read send project peer name role clear help
 * @complete project: add use del
 * @complete peer: add del
 * @complete heartbeat: off
 */
export function command_a2a(args: string): string {
  const s = loadState();
  const raw = (args || "").trim();
  if (!raw) return cmdStatus(s);
  const sp = raw.indexOf(" ");
  const sub = (sp < 0 ? raw : raw.slice(0, sp)).toLowerCase();
  const rest = sp < 0 ? "" : raw.slice(sp + 1).trim();
  if (sub === "peers") return cmdPeers(s);
  if (sub === "discover" || sub === "scan") {
    discover();
    return "已广播一轮 hello（同网段 mizar 节点收到后会回 hello）。\n" +
      "稍等一两秒再 /a2a peers 看结果（当前已知 " + peerCount() + " 个）。";
  }
  if (sub === "inbox") return cmdInbox(s, rest);
  if (sub === "read") return cmdRead(s, rest);
  if (sub === "send") return cmdSend(s, rest);
  if (sub === "project") return cmdProject(s, rest);
  if (sub === "peer") return cmdPeer(s, rest);
  if (sub === "name") return cmdName(s, rest);
  if (sub === "role") return cmdRole(s, rest);
  if (sub === "heartbeat" || sub === "hb") return cmdHeartbeat(s, rest);
  if (sub === "clear") return cmdClear(s);
  if (sub === "help" || sub === "-h" || sub === "--help") return cmdHelp();
  return "未知子命令: " + sub + "\n" + cmdHelp();
}

// ── 工具（给模型直接调用，等价于 /a2a 子命令） ────────────────
//
// 为什么要有工具：斜杠命令（/a2a ...）只能用户自己敲，模型调不到；
// 没有工具时每次收发都得临时拼 UDP 包。这里把收发动作包装成工具，
// 模型直接 a2a_send / a2a_inbox / a2a_read 即可（走同一份 state 与协议）。

function parseToolArgs(args: string): any {
  let raw: any = {};
  try { raw = JSON.parse(args || "{}"); } catch (e) { raw = {}; }
  if (raw && raw.args) {
    try { return typeof raw.args === "string" ? JSON.parse(raw.args) : raw.args; } catch (e) { return {}; }
  }
  return raw || {};
}

/**
 * 通过 A2A 局域网通道给其他 mizar 节点发消息（等价 /a2a send）。
 * 何时用：需要通知同网段或已配静态地址的同事 agent（如 dev、jragent）时。
 * 参数: {to: string 目标 <名字>|*|#项目id|@, text: string 消息正文}
 */
export function tool_a2a_send(args: string): string {
  const p = parseToolArgs(args);
  const to = String(p.to || "").trim();
  const text = String(p.text || p.body || p.message || "").trim();
  if (!to) return "❌ 需要 to（<名字> | * 所有人 | #<项目id> | @ 当前项目）";
  if (!text) return "❌ 需要 text（消息正文）";
  return cmdSend(loadState(), to + " " + text);
}

/**
 * 查看 A2A 收件箱（等价 /a2a inbox）。
 * 何时用：想知道有没有人发消息过来时；序号可用于 a2a_read。
 * 参数: {all?: boolean 是否包含已读}
 */
export function tool_a2a_inbox(args: string): string {
  const p = parseToolArgs(args);
  return cmdInbox(loadState(), p.all ? "all" : "");
}

/**
 * 读一条 A2A 消息全文并标记已读（等价 /a2a read）。
 * 何时用：a2a_inbox 看到有未读、需要看正文时。
 * 参数: {id: string 序号或 8 位 id 前缀}
 */
export function tool_a2a_read(args: string): string {
  const p = parseToolArgs(args);
  const key = String(p.id || p.seq || p.n || "").trim();
  if (!key) return "❌ 需要 id（序号见 a2a_inbox，或 8 位 id 前缀）";
  return cmdRead(loadState(), key);
}

/**
 * 列出 A2A 已知节点（在线/离线、角色、项目、地址）（等价 /a2a peers）。
 * 何时用：发消息前先看对方在不在线。
 * 参数: {}
 */
export function tool_a2a_peers(args: string): string {
  return cmdPeers(loadState());
}

/**
 * 主动广播一轮 hello 探测同网段 A2A 节点（等价 /a2a discover）。
 * 何时用：a2a_peers 为空、或刚改完配置想看谁能收到。
 * 参数: {}
 */
export function tool_a2a_discover(args: string): string {
  discover();
  return "已广播一轮 hello（当前已知 " + peerCount() + " 个）。稍等 1~2 秒再看 a2a_peers。";
}

/**
 * 查看 A2A 状态总览（名字、监听、心跳、inbox 未读数、配置文件路径）（等价 /a2a）。
 * 何时用：排查收发不通、确认自己是哪个名字/端口时。
 * 参数: {}
 */
export function tool_a2a_status(args: string): string {
  return cmdStatus(loadState());
}
