// @version 1.8.0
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
 * 中转（relay，默认开）：跨网段时不必每个节点都互配 peers —— 夹在两个网络中间的
 * 节点（比如一台双网卡机器连着 LanA 和 LanB）会自动当跳板：收到的 hello/beat 和
 * 「不是只发给我的」msg 原样转发给其它地址（组播 + 广播 + 已学到的 peer 地址）。
 * 防环三件套：hops 上限（默认 2）+ 同一 id 只转发一次 + 不回传给来包地址。
 * 于是两侧节点互相看见时，对方的 addr 记的就是中转机地址 = 经由它的路由。
 * 关掉：/a2a relay off（纯端到端，不当别人的跳板）。
 *
 * 鉴权与降级（v1.6.0）：a2a.json 配了 secret 就必须验签（hello/beat/msg 都带
 * sig=sha256(secret|t|id|from|to|body|ts)）。**验签不过的 msg 不丢弃，而是降级**：
 * 进 inbox 并标 unverified，**永不自动投喂 AI**（要人 /a2a accept）；hello/beat
 * 直接丢（不进 peer 表）；未验签的包也不转发。黑名单（blocklist）按
 * 名字 / instance id / ip / mac 任一命中 → 整包丢弃（连 inbox 都不进）。
 *
 * 安全约定（manual 模式，默认）：**收到消息只进 inbox + 状态栏计数 + 主动提示
 * 用户（notify_user），绝不自动注入模型上下文**。用户必须主动 /a2a read <序号>
 * 查看，自己决定怎么处理。
 *
 * mode=auto（可信环境构建智能体集群用，默认 manual）：收到消息后**直接喂进 AI
 * 输入**（宿主函数 ai_input），AI 直接响应；input_mode 选「插话 steer」（默认，
 * 正在跑就 Steer 进当前循环）或「排队 queue」（本轮结束后再发）。
 * ⚠ auto 等于把外部内容写进模型上下文：只在可信的伙伴/内网用，公网别开。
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
 *   /a2a relay [on|off] [maxhops] 是否当跳板中转（默认开，最多 2 跳）
 *   /a2a mode [manual|auto]     自动模式（默认 manual 只提示；auto 直接进 AI 输入）
 *   /a2a input [steer|queue]    自动模式的输入方式（默认 steer 插话；queue 排队）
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
// pending_trust 上限：未确认的首次配对只留最新的这么多个（防「陌生人换名字刷表」撑爆 a2a.json）
const MAX_PENDING = 30;
// 通知频控（防 DoS：不能无限给用户推「🆕 首次配对待确认」，否则一条 udp 包 = 一条 IM 消息）
const NOTIFY_PER_KEY_SEC = 600;  // 同一 key（如 pending:dev:abcd1234）10 分钟最多 1 条
const NOTIFY_WIN_SEC = 60;       // 全局窗口
const NOTIFY_WIN_MAX = 6;        // 窗口内最多 6 条，超出丢弃（并累计一个 suppressed 计数）
// 落盘合并：UDP 泛洪时每条消息 / 每个陌生公钥都会 saveState（整份 a2a.json 重写）。
// 不限速就是「一条包一次全量写盘」的 IO DoS → 1 秒最多写一次，其余攒到下次。
const SAVE_MIN_INTERVAL = 1;
const MAX_PEERS = 200;           // peer 表上限（陌生人换名字刷表时先淘汰最久没见到的）
// hello 回话限速（防放大攻击）：一条 hello(probe) 会让我们广播一次；不限速就是放大器。
const HELLO_REPLY_WIN_SEC = 10;
const HELLO_REPLY_WIN_MAX = 3;
const HELLO_REPLY_PER_IP_SEC = 5;
// 收包总预算：超过就是泛洪，直接丢弃（防 CPU 被 JSON.parse / 验签占满）
const PKT_WIN_SEC = 1;
const PKT_WIN_MAX = 300;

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
  pub?: string; // 对方名片里的 Ed25519 公钥（可能未确认）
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
  // unverified 该条来自「未通过验签」的包：只展示、**永不自动投喂 AI**
  // （降级成手动：要 /a2a read 看、/a2a accept 才交给 AI）。
  unverified?: boolean;
  // fromIP 包的来源 IP（黑名单按 ip/mac 匹配要用）。
  fromIP?: string;
  // trust 身份鉴权状态（pending 首次配对未确认 / legacy 老节点无公钥 / bad 签名无效）。
  trust?: string;
}

interface TrustedPeer {
  pub: string;   // 32B 公钥 hex
  since: number; // 首次确认时间（unix 秒）
  ip?: string;   // 最近一次来源 IP（只观察，DHCP 会变，不做硬判据）
  mac?: string;  // 最近一次来源 MAC（只观察/告警用）
  last?: number;
}

interface PendingPeer {
  pub: string;
  first: number;
  last: number;
  count: number;
  ip?: string;
  mac?: string;
  // keychange=true 表示：这个名字本来已 trusted，但这次来的公钥不一样
  // （可能换机器/重装，也可能是冒名）→ 必须人确认后才更新
  keychange?: boolean;
}

interface A2AState {
  name: string;
  role: string;
  port: number;
  group: string;
  secret: string;
  heartbeat_sec?: number; // 心跳间隔（秒）；0 = 关闭；缺省 = DEFAULT_HEARTBEAT_SEC
  mode?: string; // manual（默认，只提示不注入）| auto（收到消息直接进 AI 输入，可信环境集群用）
  auto_from?: string[]; // auto 模式的白名单：只有这些 from 的消息才自动喂 AI（空=不限制，只靠签名）
  input_mode?: string; // auto 模式下的输入方式：steer（默认，插话）| queue（排队）
  idle_show?: boolean; // manual 模式下「空闲时把消息全文直接显示给用户」（默认 true）
  peers: string[]; // 静态 peer 地址（"ip:port"）——跨网段时组播广播到不了，靠它单播捎带
  relay?: boolean; // 是否当跳板转发别人的包（默认 true；false = 纯端到端）
  // blocklist 黑名单条目：名字 / ip / mac / instance-id 任一命中即屏蔽（连 inbox 都不进）
  blocklist?: string[];
  // priv 本机 Ed25519 私钥（32B seed hex）——首次启动自动生成，**不外传**（只用于签自己的包）
  priv?: string;
  // pub 本机 Ed25519 公钥（32B hex）——随名片广播，别人用它验我们的签名
  pub?: string;
  // trusted 已人工确认的伙伴公钥：{ 名字: { pub, since, ip?, mac?, last? } }
  // 只有名字在这里、且用它记的公钥验签通过，才算 trusted。
  trusted?: Record<string, TrustedPeer>;
  // pending_trust 待确认的首次配对：{ 名字: { pub, first, last, count, ip?, mac? } }
  // 收到它的包、签名有效，但公钥尚未经用户确认 —— 这时消息一律降级（进 inbox 不投 AI）。
  pending_trust?: Record<string, PendingPeer>;
  relay_maxhops?: number; // 中转跳数上限（默认 2，范围 1~6）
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
    mode: String(o.mode || "").toLowerCase() === "auto" ? "auto" : "manual",
    auto_from: (Array.isArray(o.auto_from) ? o.auto_from : []).map(function (x: any) { return String(x || "").trim(); })
      .filter(function (x: string) { return x.length > 0; }),
    input_mode: String(o.input_mode || "").toLowerCase() === "queue" ? "queue" : "steer",
    idle_show: o.idle_show === undefined || o.idle_show === null ? true : !!o.idle_show,
    peers: (Array.isArray(o.peers) ? o.peers : []).map(function (x: any) { return String(x || "").trim(); })
      .filter(function (x: string) { return x.length > 0; }),
    relay: o.relay === false || String(o.relay || "").toLowerCase() === "off" ? false : true,
    relay_maxhops: Number(o.relay_maxhops) > 0 ? Math.min(6, Math.floor(Number(o.relay_maxhops))) : 2,
    blocklist: (Array.isArray(o.blocklist) ? o.blocklist : []).map(function (x: any) { return String(x || "").trim(); })
      .filter(function (x: string) { return x.length > 0; }),
    priv: String(o.priv || ""),
    pub: String(o.pub || ""),
    trusted: o.trusted && typeof o.trusted === "object" ? o.trusted : {},
    pending_trust: o.pending_trust && typeof o.pending_trust === "object" ? o.pending_trust : {},
    projects: Array.isArray(o.projects) ? o.projects : [],
    current: String(o.current || ""),
    inbox: Array.isArray(o.inbox) ? o.inbox : [],
  };
  return st;
}

let saveDirty = false;
let saveTimer = "";
let lastSaveAt = 0;

// flushState 立刻把内存状态写盘（合并写入的实际落盘点）。
function flushState(): void {
  if (!st || !saveDirty) return;
  saveDirty = false;
  lastSaveAt = time_unix();
  try {
    fs_write(statePath(), JSON.stringify(st, null, 2) + "\n");
  } catch (e) {
    try { log("a2a saveState: " + e); } catch (e2) { /* ignore */ }
  }
}

// saveState 立刻写盘（用户命令、信任变更这类低频路径用，改动必须马上可见）。
function saveState(): void {
  if (!st) return;
  saveDirty = true;
  flushState();
}

// saveStateSoon 折中限速（**收包热路径**用）：
//   正常情况（每秒 <= SAVE_BURST 次写入）→ 立刻写盘，行为与以前一样（命令结果马上可见）；
//   一旦超过突发额度（泛洪）→ 降为每 SAVE_MIN_INTERVAL 秒最多一次，其余攒进定时器合并写。
// 为什么要它：UDP 泛洪时每条 msg / 每个陌生公钥都触发整份 a2a.json 重写 → 磁盘与 CPU 被打满。
const SAVE_BURST = 3; // 同一个 1 秒窗口内允许的「立即写」次数
let saveWinStart = 0;
let saveWinCount = 0;

function saveStateSoon(): void {
  if (!st) return;
  saveDirty = true;
  const now = time_unix();
  if (now - saveWinStart >= 1) {
    saveWinStart = now;
    saveWinCount = 0;
  }
  if (saveWinCount < SAVE_BURST && now - lastSaveAt >= 0) {
    saveWinCount++;
    flushState();
    return;
  }
  if (!saveTimer) {
    saveTimer = every(SAVE_MIN_INTERVAL * 1000, function () {
      saveTimer = "";
      flushState();
    });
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
  const np = Object.keys(loadState().pending_trust || {}).length;
  const text = "peer " + peerCount() + " msg " + unreadCount() + (np > 0 ? " ⏳" + np + "待确认" : "");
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
    pub: ensureKeypair().pub, // Ed25519 公钥：对方用它验我们的签名（首次配对还需人工确认）
    ts: time_unix(),
  };
}

// ── 报文鉴权（secret + SHA-256 签名）──────────────
//
// 威胁：a2a 是局域网明文 UDP，任何人（`nc -u` 都行）都能往 7801 丢包。
// mode=auto 时收到 msg 直接进 AI 输入 = 外部可控制本机 Agent。
// 约定：a2a.json 配了 secret（各节点同一个随机串）就必须验签，验不过**直接丢弃**，
// 连 inbox 都不进（免得被当噪音）。
// 签名字段：t / id / from(或 name) / to / body / ts —— 中转只改 hops/via，不影响签名。
// ── 身份鉴权：Ed25519 非对称签名 + 首次配对需人工确认（TOFU）─────
//
// 为什么不用共享 secret：secret 全集群一份 → 任何持它的节点都能把 from 伪造成别人。
// 现在改成：
//   • 每节点一对 Ed25519 密钥（a2a.json 的 priv/pub），**首次启动自动生成**；
//     私钥只留本机，公钥随名片（hello/beat 的 pub 字段）广播。
//   • 出站包签名 sig = ed25519_sign(priv, payload)，payload 里**含 pub 本身**，
//     所以换公钥必须重新签名（换不了别人的签名）。
//   • 入站按 from（msg）/ name（hello/beat）查 trusted[name].pub 验签：
//     - trusted 且验过  → "trusted"（唯一允许 mode=auto 自动投喂 AI 的状态）
//     - 验签有效但该 pub 未确认 → "pending"：记进 pending_trust，**通知用户确认**
//     - 名字已 trusted 但 pub 变了 → "pending" 且 keychange=true（可能换机器/重装，也可能冒名）
//     - 签名无效/缺失 → "bad"
//     - 老节点（无 pub，只有共享 secret 的 sha256 sig）→ "legacy"
//   • 非 trusted 一律按「降级」处理：msg 仍进 inbox 但标 unverified，**永不自动投喂 AI**。
// 确认动作必须是**用户显式执行** `/a2a trust accept <名字>`（杜绝第三方先到先得 TOFU 抢占）。

function payloadOf(p: any): string {
  const name = String(p.from || p.name || "");
  return [String(p.t || ""), String(p.id || ""), name, String(p.to || ""),
    String(p.body || ""), String(p.ts || ""), String(p.pub || "")].join("\x1f");
}

// ensureKeypair 保证本机有 Ed25519 密钥对（没有就生成并落盘）。
function ensureKeypair(): { priv: string; pub: string } {
  const s = loadState();
  if (s.priv && s.pub) return { priv: s.priv, pub: s.pub };
  const out = String(ed25519_keygen() || "");
  const k = JSON.parse(out);
  s.priv = String(k.priv || "");
  s.pub = String(k.pub || "");
  saveState();
  try { log("a2a: 已生成 Ed25519 身份密钥，公钥 " + s.pub.slice(0, 16) + "…（/a2a trust 查看）"); } catch (e) { /* ignore */ }
  return { priv: s.priv, pub: s.pub };
}

function signPacket(p: any): string {
  const s = loadState();
  if (!s.priv) return "";
  return String(ed25519_sign(s.priv, payloadOf(p)) || "");
}

// verifyResult 验签结果：trusted / pending / legacy / bad。
// 同时把「待确认的首次配对」记进 pending_trust（不改 trusted）。
function verifyPacket(p: any, fromIP: string): string {
  const s = loadState();
  const name = String(p.from || p.name || "");
  const pub = String(p.pub || "");
  const sig = String(p.sig || "");
  const tp = (s.trusted || {})[name];

  // 有信任记录（或对方报了公钥）：必须用 Ed25519 验
  if (pub) {
    const okSig = !!sig && !!ed25519_verify(pub, payloadOf(p), sig);
    if (tp && tp.pub) {
      if (pub === tp.pub) {
        if (!okSig) return "bad";
        touchTrusted(name, fromIP);
        return "trusted";
      }
      // 名字已 trusted 但公钥变了 → 待确认（keychange）
      notePending(name, pub, fromIP, true);
      return okSig ? "pending" : "bad";
    }
    if (tp && !tp.pub) {
      // 老记录没存 pub（不该出现，容错）
      notePending(name, pub, fromIP, false);
      return okSig ? "pending" : "bad";
    }
    if (okSig) {
      notePending(name, pub, fromIP, false);
      return "pending";
    }
    return "bad";
  }

  // 对方没报公钥（老版本节点）：退回共享 secret 的 sha256 签名，标 legacy（仍不投 AI）
  if (!s.secret) return "legacy";
  const want = hash_sha256(s.secret + "|" + String(p.t || "") + "|" + String(p.id || "") + "|" +
    name + "|" + String(p.to || "") + "|" + String(p.body || "") + "|" + String(p.ts || ""));
  if (sig && sig === want) return "legacy";
  return "bad";
}

// touchTrusted 已信任伙伴的「最近来源 IP/MAC」只做观察更新。
// 为什么不做硬判据：家用/办公网 DHCP 会换 IP，MAC 一般不变但换网卡/虚拟网卡也会变。
// 所以 IP/MAC 变了只更新记录 + 记一条日志，**不撤销信任**（撤销由用户手动 /a2a trust remove）。
function touchTrusted(name: string, fromIP: string): void {
  const s = loadState();
  const t = (s.trusted || {})[name];
  if (!t) return;
  const now = time_unix();
  let changed = "";
  if (fromIP && t.ip !== fromIP) {
    if (t.ip) changed = "ip " + t.ip + " → " + fromIP;
    t.ip = fromIP;
  }
  if (fromIP) {
    const mac = macOfIP(fromIP);
    if (mac && t.mac !== mac) {
      if (t.mac) changed += (changed ? "，" : "") + "mac " + t.mac + " → " + mac;
      t.mac = mac;
    }
  }
  t.last = now;
  saveStateSoon();
  if (changed) {
    try { log("a2a: 伙伴 " + name + " 来源变化（" + changed + "）——已信任不变，仅记录"); } catch (e) { /* ignore */ }
  }
}

// ── 通知频控（防 DoS）────────────────────────────
//
// 威胁：UDP 7801 是**无认证的入站面**——任何人每秒发 100 个带新名字/新公钥的包，
// 就会触发 100 条 notify_user（在飞书里就是 100 条消息）。这既是骚扰也是实打实的
// 消息轰炸/成本放大。所以所有「外部触发」的 notify 都要过闸：
//   1) 同 key（同一个人/公钥/ip）NOTIFY_PER_KEY_SEC 内只发 1 条；
//   2) 全局每 NOTIFY_WIN_SEC 最多 NOTIFY_WIN_MAX 条，超出直接丢（记 suppressed）。
// 关键通知（如 trust 变更结果）不走这里，走 notifyImportant。

let ntfWinStart = 0;
let ntfWinCount = 0;
let ntfSuppressed = 0;
const ntfLastAt: Record<string, number> = {};
const ntfOrder: string[] = [];

function notifyThrottled(key: string, text: string): boolean {
  const now = time_unix();
  const last = ntfLastAt[key] || 0;
  if (last && now - last < NOTIFY_PER_KEY_SEC) {
    ntfSuppressed++;
    return false;
  }
  if (now - ntfWinStart >= NOTIFY_WIN_SEC) {
    ntfWinStart = now;
    ntfWinCount = 0;
  }
  if (ntfWinCount >= NOTIFY_WIN_MAX) {
    ntfSuppressed++;
    return false;
  }
  ntfLastAt[key] = now;
  ntfOrder.push(key);
  while (ntfOrder.length > 500) {
    const oldKey = ntfOrder.shift();
    if (oldKey) delete ntfLastAt[oldKey];
  }
  ntfWinCount++;
  try { notify_user(text); } catch (e) { return false; }
  return true;
}

// suppressedNote 给命令输出用：告诉用户被频控压掉了多少条（说明「不是没提醒，是节流了」）。
function suppressedNote(): string {
  if (ntfSuppressed <= 0) return "";
  const n = ntfSuppressed;
  ntfSuppressed = 0;
  return "\n（期间有 " + n + " 条通知被频控节流，/a2a trust 可看全部）";
}

// notePending 记一笔「待确认的首次配对」（同一 pub 只累加次数，不改 first）。
function notePending(name: string, pub: string, fromIP: string, keychange: boolean): void {
  const s = loadState();
  if (!s.pending_trust) s.pending_trust = {};
  const cur = s.pending_trust[name];
  const now = time_unix();
  const mac = fromIP ? macOfIP(fromIP) : "";
  if (cur && cur.pub === pub) {
    cur.last = now;
    cur.count = (cur.count || 0) + 1;
    if (fromIP) cur.ip = fromIP;
    if (mac) cur.mac = mac;
    saveStateSoon();
    return;
  }
  s.pending_trust[name] = {
    pub: pub, first: now, last: now, count: 1, ip: fromIP, mac: mac, keychange: keychange,
  };
  // 表限长：陌生人换名字刷表时只留最新 MAX_PENDING 个（按 last 倒序淘汰）
  const pn = Object.keys(s.pending_trust);
  if (pn.length > MAX_PENDING) {
    pn.sort(function (a: string, b: string) {
      return (s.pending_trust![a].last || 0) - (s.pending_trust![b].last || 0);
    });
    const drop = pn.length - MAX_PENDING;
    for (let i = 0; i < drop; i++) delete s.pending_trust![pn[i]];
  }
  saveStateSoon();
  // 提醒**走频控**：同一个 (名字+公钥前缀) 10 分钟最多 1 条，全局 60s 最多 6 条。
  // 否则一个每秒 100 包的扫描脚本就能把飞书刷爆（既是骚扰也是成本放大）。
  notifyThrottled("pending:" + name + ":" + pub.slice(0, 8),
    (keychange ? "⚠ A2A 公钥变更待确认：" : "🆕 A2A 首次配对待确认：") + name +
    "  公钥 " + pub.slice(0, 16) + "…" + (fromIP ? "  来自 " + fromIP : "") +
    "\n   → /a2a trust 查看 ｜ /a2a trust accept " + name + " 确认（确认后才会自动接收/自动投喂）");
}

// ── 黑名单（名字 / id / ip / mac 任意命中即屏蔽）──────
//
// 目的：挡住垃圾信息（扫段脚本、同事机器上误开的节点、被冒名的包）。
// 匹配规则（条目里含 ':' 且段数=6 或以 '-' 分隔 12 位 → 当 MAC；含 '.' → 当 IP；
// 其它 → 当「名字或 instance id」）。支持末尾 '*' 前缀通配（如 192.168.1.*）。
// ip→mac 用本机 ARP 表（ip neigh / arp -n）现查现用，查不到就只有 ip 能匹配。

const macCache: Record<string, string> = {};

function ipOf(addr: string): string {
  const v = String(addr || "");
  const i = v.lastIndexOf(":");
  return i > 0 ? v.slice(0, i) : v;
}

// macOfIP 查本机 ARP 表里该 ip 的 mac（查不到返回 ""，结果缓存 60s 粒度）。
function macOfIP(ip: string): string {
  if (!ip) return "";
  const hit = macCache[ip];
  if (hit !== undefined) return hit;
  let mac = "";
  try {
    if (typeof shell_exec === "function") {
      let out = "";
      try { out = String(shell_exec("ip neigh show " + ip) || ""); } catch (e) { out = ""; }
      let m = out.match(/lladdr\s+([0-9a-fA-F:]{17})/);
      if (!m) {
        try { out = String(shell_exec("arp -a " + ip) || ""); } catch (e2) { out = ""; }
        m = out.match(/([0-9a-fA-F]{2}(?:[:-][0-9a-fA-F]{2}){5})/);
      }
      if (m) mac = m[1].toLowerCase().replace(/-/g, ":");
    }
  } catch (e) { mac = ""; }
  macCache[ip] = mac;
  return mac;
}

// entryIsMAC 条目是否像 MAC；entryIsIP 是否像 IP（含通配）。
function looksLikeMAC(v: string): boolean {
  const x = v.trim().toLowerCase();
  // 完整 6 段 MAC，或带通配的前缀写法（aa:bb:cc:* / aa:bb*）
  if (/^([0-9a-f]{2}[:-]){5}[0-9a-f]{2}$/.test(x)) return true;
  return /^([0-9a-f]{2}[:-])*[0-9a-f]{0,2}\*$/.test(x) && x.indexOf(":") >= 0;
}
function looksLikeIP(v: string): boolean {
  const x = v.trim();
  return /^[0-9]{1,3}(\.[0-9]{1,3}){3}(\*)?$/.test(x) || /^[0-9.]+\*$/.test(x);
}

// matchWild 条目支持末尾 '*' 前缀匹配。
function matchWild(entry: string, val: string): boolean {
  const e = entry.trim().toLowerCase();
  const v = String(val || "").trim().toLowerCase();
  if (!e || !v) return false;
  if (e.slice(-1) === "*") return v.indexOf(e.slice(0, -1)) === 0;
  return e === v;
}

// blockedBy 黑名单命中判定：名字 / instance id / ip / mac 任一命中就 true。
// 返回命中的条目（空串 = 没命中），便于日志说明。
function blockedBy(p: any, fromIP: string): string {
  const bl = loadState().blocklist || [];
  if (bl.length === 0) return "";
  const from = String(p.from || p.name || "");
  const inst = String(p.instance || "");
  let mac = "";
  for (let i = 0; i < bl.length; i++) {
    const e = String(bl[i] || "").trim();
    if (!e) continue;
    if (looksLikeMAC(e)) {
      if (!mac) mac = macOfIP(fromIP);
      if (mac && matchWild(e, mac)) return e;
      // 条目里带通配的 MAC（如 1c:67:*）也按 MAC 处理
      continue;
    }
    if (looksLikeIP(e)) {
      if (fromIP && matchWild(e, fromIP)) return e;
      continue;
    }
    if (matchWild(e, from) || matchWild(e, inst)) return e;
  }
  return "";
}

let blockLogged = 0;

function logBlocked(entry: string, from: string, fromIP: string): void {
  blockLogged++;
  if (blockLogged > 3) return; // 只记前 3 条，免得被刷屏
  try {
    log("a2a: 黑名单命中「" + entry + "」→ 丢弃 from=" + (from || "?") + (fromIP ? " ip=" + fromIP : ""));
  } catch (e) { /* ignore */ }
}

let badSigLogged = 0;

function rejectBadSig(t: string, from: string): void {
  badSigLogged++;
  if (badSigLogged > 3) return; // 只记前 3 条，避免被刷屏
  try {
    log("a2a: 身份校验失败 " + t + " 包（from=" + (from || "?") + "）——公钥未确认/签名无效/" +
      "或对方是老节点而本机配了 secret；msg 会降级进 inbox，hello/beat 直接丢弃");
  } catch (e) { /* ignore */ }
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

// ── 中转（relay）────────────────────────────────
//
// 场景：peerA 在 LanA 与 LanB 之间（双网卡），两侧各有 mizar 节点。组播/广播出不了
// 网段，两侧本来互相看不见；把 peerA 当跳板即可（不需要每对节点都配静态 peers）：
//   • hello/beat 原样转发 → 两侧节点互相看见；对方 addr 记成 peerA 的地址 = 经由它的路由
//   • msg 若不是「精确发给我」→ 转发（to=* / #项目 命中自己时本地处理 + 也转发）
// 防环：hops 上限（默认 2）+ 同一 id 只转发一次 + 不回传给来包地址/via 里的节点。

const RELAY_ID_MAX = 400;
const relayIds: Record<string, number> = {};
const relayOrder: string[] = [];

// 中转日志：hello/beat 是心跳/发现包（每 15s 一轮 × 每个节点，还会互相转发），
// 逐条打印会把后台日志刷满（实测每天几千行） —— 这类包**完全不打印**，只静默计数。
// 只有 msg（真消息）才记日志，且 60s 窗口内最多一行（带窗口里的条数）。
const RELAY_LOG_SEC = 60;
let relayLogAt = 0;
let relayLogMsg = 0;
let relayLogLast = "";

function relayLog(p: any, id: string, hops: number, n: number): void {
  const t = String(p.t || "?");
  if (t !== "msg") return; // 心跳/发现包不打印（见上）
  const now = time_unix();
  relayLogMsg++;
  relayLogLast = t + " id=" + id.slice(0, 8) + " from=" + String(p.from || p.name || "?") +
    " hops=" + hops + " → " + n + " 个目标";
  if (relayLogAt > 0 && now - relayLogAt < RELAY_LOG_SEC) return; // 窗口内攒着，只在窗口头打一行
  relayLogAt = now;
  const cnt = relayLogMsg;
  relayLogMsg = 0;
  try {
    log("a2a: 中转 " + (cnt > 1 ? cnt + " 个消息，最近 " : "") + relayLogLast +
      (cnt > 1 ? "（每 " + RELAY_LOG_SEC + "s 最多一行）" : ""));
  } catch (e) { /* ignore */ }
}

// relaySeen 这个包 id 是否已经转发过（转发用独立表，不占 handleMsg 的去重表）。
function relaySeen(id: string): boolean {
  if (!id) return true; // 没有 id 的包不转发（无法去重，宁可不转）
  if (relayIds[id]) return true;
  relayIds[id] = time_unix();
  relayOrder.push(id);
  while (relayOrder.length > RELAY_ID_MAX) {
    const old = relayOrder.shift();
    if (old) delete relayIds[old];
  }
  return false;
}

function relayOn(): boolean {
  return loadState().relay !== false;
}

function relayMaxHops(): number {
  const n = Number(loadState().relay_maxhops);
  if (!isFinite(n) || n < 1) return 2;
  return Math.min(6, Math.floor(n));
}

// relayForward 把收到的包原样转发出去（hops+1、via 追加自己）。
// 返回 true 表示真的发出去了。
function relayForward(p: any, fromAddr: string): boolean {
  if (!relayOn() || !udpSock) return false;
  const hops = Number(p.hops) || 0;
  if (hops >= relayMaxHops()) return false;
  const id = String(p.id || "");
  if (relaySeen(id)) return false;
  const s = loadState();
  const via: string[] = Array.isArray(p.via) ? p.via.map(function (x: any) { return String(x); }) : [];
  const out = Object.assign({}, p, { hops: hops + 1, via: via.concat([s.name]) });
  const data = JSON.stringify(out);
  // 不回头：来包地址，以及 via 里已走过的节点（它们的地址我们可能学过）
  const skip: Record<string, boolean> = {};
  if (fromAddr) skip[fromAddr] = true;
  for (let i = 0; i < via.length; i++) {
    const pi = peers[via[i]];
    if (pi && pi.addr) skip[pi.addr] = true;
  }
  const targets: string[] = [];
  const added: Record<string, boolean> = {};
  function push(a: string): void {
    const v = String(a || "").trim();
    if (!v || added[v] || skip[v]) return;
    added[v] = true;
    targets.push(v);
  }
  // 组播 + 广播（自己的其它网段上照样能到）+ 已学到的/静态的 peer 地址（跨网段靠单播）
  push(s.group + ":" + s.port);
  push("255.255.255.255:" + s.port);
  const ex = extraAddrs();
  for (let i = 0; i < ex.length; i++) push(ex[i]);
  let n = 0;
  for (let i = 0; i < targets.length; i++) {
    try { udp_send(udpSock, targets[i], data); n++; } catch (e) { /* ignore */ }
  }
  if (n > 0) relayLog(p, id, hops + 1, n);
  return n > 0;
}

// relayHelloBeat 发现类包（hello/beat）也要转发，否则两边互相看不见。
function relayHelloBeat(p: any, fromAddr: string): void {
  try { relayForward(p, fromAddr); } catch (e) { /* ignore */ }
}

// broadcastHello(probe=true) 广播一次 hello。
// probe=true 表示「我在探测，收到请回我一条 hello」（启动 / /a2a discover 用）。
// 对方收到 probe 会回一条 probe=false 的 hello —— 只回一次，不会互相刷。
function broadcastHello(probe: boolean): void {
  const pkt = Object.assign({ t: "hello", id: uuid(), probe: probe }, myCard());
  pkt.sig = signPacket(pkt);
  sendAll(JSON.stringify(pkt));
}

// broadcastBeat 心跳：只带名片，不要求回复（收到不触发任何回包）。
function broadcastBeat(): void {
  const pkt = Object.assign({ t: "beat", id: uuid() }, myCard());
  pkt.sig = signPacket(pkt);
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

// helloReplyOk 是否允许为这条 probe 回一次 hello（限速，防放大）。
let hrWinStart = 0;
let hrWinCount = 0;
const hrPerIP: Record<string, number> = {};

function helloReplyOk(fromIP: string): boolean {
  const now = time_unix();
  if (now - hrWinStart >= HELLO_REPLY_WIN_SEC) {
    hrWinStart = now;
    hrWinCount = 0;
  }
  if (hrWinCount >= HELLO_REPLY_WIN_MAX) return false;
  const k = fromIP || "?";
  const last = hrPerIP[k] || 0;
  if (last && now - last < HELLO_REPLY_PER_IP_SEC) return false;
  hrPerIP[k] = now;
  hrWinCount++;
  return true;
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
    pub: String(p.pub || ""),
  };
  if (isNew && Object.keys(peers).length > MAX_PEERS) {
    // 表满：先踢最久没见到的（陌生人换名字刷表时，不会把真伙伴挤掉——真伙伴会持续心跳）
    const ks = Object.keys(peers);
    ks.sort(function (a: string, b: string) { return peers[a].seen - peers[b].seen; });
    const drop = ks.length - MAX_PEERS;
    for (let i = 0; i < drop; i++) delete peers[ks[i]];
  }
  if (isNew) {
    try { log("a2a: 新 peer " + name + " (" + peers[name].role + ")"); } catch (e) { /* ignore */ }
    // 新 peer 第一次见 → 立刻广播一次自己的 hello，让对方也马上知道我们（只回一次，收敛）
    broadcastHello(false);
  }
  // 对方在探测（启动 / /a2a discover）→ 回一条 hello，让对方也拿到我们的名片。
  // 不设这个「回话」，重载后 peer 表为空时对方已经认识我们、不会再 hello 过来。
  // ⚠ 必须限速：一条 hello(probe) 换我们一次广播，不限制就是现成的**放大攻击**器。
  if (p.probe === true && helloReplyOk(fromIP)) {
    broadcastHello(false);
  }
  updateStatusBar();
}

// autoAllowed 这个 from 是否在 auto 白名单内（auto_from 为空 = 不限制，只靠签名）。
function autoAllowed(from: string): boolean {
  const af = loadState().auto_from || [];
  if (af.length === 0) return true;
  return af.indexOf(from) >= 0;
}

// hostAIInput 把一段文本喂进「AI 输入」（宿主函数 ai_input(text, mode)）。
// 老版本 mizar 没有这个宿主函数（热重载早于升级）→ typeof 守卫后返回 false，
// 插件据此回落成 notify_user 提示，不会抛异常。
function hostAIInput(text: string, mode: string): boolean {
  try {
    if (typeof ai_input !== "function") return false;
    // @ts-ignore 宿主函数（见 internal/engine/hostdoc.go ai_input）
    return !!ai_input(text, mode);
  } catch (e) {
    try { log("a2a: ai_input 调用失败: " + e); } catch (e2) { /* ignore */ }
    return false;
  }
}

// hostIsBusy 当前是否有任务在跑（宿主函数 is_busy()）。
// 老版本 mizar 没这个宿主函数（typeof 守卫）→ 返回 false（当作空闲）。
function hostIsBusy(): boolean {
  try {
    if (typeof is_busy !== "function") return false;
    // @ts-ignore 宿主函数（见 internal/engine/hostdoc.go is_busy）
    return !!is_busy();
  } catch (e) { return false; }
}

// hostUISay 把文本作为系统提示行直接显示给用户（宿主函数 ui_say(text)），
// 只显示、不进模型上下文。返回是否真有接收端显示了。
function hostUISay(text: string): boolean {
  try {
    if (typeof ui_say !== "function") return false;
    // @ts-ignore 宿主函数（见 internal/engine/hostdoc.go ui_say）
    return !!ui_say(text);
  } catch (e) {
    try { log("a2a: ui_say 调用失败: " + e); } catch (e2) { /* ignore */ }
    return false;
  }
}

// msgCard 把一条消息拼成给用户看的完整卡片（idle_show 用，含正文全文）。
function msgCard(m: Msg, seq: number): string {
  const from = m.from + (m.fromRole ? "（" + m.fromRole + "）" : "");
  const proj = m.project ? " · 项目 " + m.project : "";
  const warn = m.unverified ? "⚠ 身份未确认（仅供参考，不会自动交给 AI）· " : "";
  return "📨 A2A 消息 #" + seq + " 来自 " + from + proj + "（" + ago(m.ts) + "）\n" + warn +
    "\n" + m.body + "\n" +
    "→ /a2a read " + seq + " 标记已读 ｜ /a2a accept " + seq + " 交给 AI ｜ /a2a inbox 看收件箱";
}

// autoPrompt 把一条 A2A 消息拼成喂给 AI 的 prompt。
// 必须自描述：AI 不知道这句话从哪来、该不该回、怎么回。所以带上来源/角色/项目/
// 消息 id，并点明回复工具（a2a_send），否则模型只会把答复打在本地聊天里。
function autoPrompt(m: Msg): string {
  const s = loadState();
  const from = m.from + (m.fromRole ? "（" + m.fromRole + "）" : "");
  const proj = m.project ? " · 项目 " + m.project : "";
  return "[A2A 消息 " + m.id.slice(0, 8) + " · 来自 " + from + proj + "]\n" +
    m.body + "\n\n" +
    "（这是 A2A 伙伴 " + m.from + " 发来的消息，请直接处理并回应；" +
    "要回消息给对方就用工具 a2a_send(\"" + m.from + "\", \"……\")。" +
    "你是 " + s.name + (s.role ? "（" + s.role + "）" : "") + "）";
}

function handleMsg(p: any, trust?: string, fromIP?: string): void {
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
  // 只有 "trusted" 算已确认身份；其余（pending / legacy / bad）都标 unverified 降级。
  if (trust && trust !== "trusted") {
    m.unverified = true;
    m.trust = trust;
  }
  if (fromIP) m.fromIP = fromIP;
  s.inbox.push(m);
  while (s.inbox.length > MAX_INBOX) s.inbox.shift();
  // mode=auto（可信环境集群）：不等用户 /a2a read，直接把这条消息喂进 AI 输入。
  // 注入成功就把该条标成已读（已经被处理了，不该再挂在未读计数里）。
  // 白名单 auto_from 非空时只对它列出的伙伴自动投喂（其余仍按 manual 待遇，等 /a2a accept）。
  let autoFed = false;
  // 未通过验签的包降级为「只进 inbox」：绝不 auto 投喂（要人 /a2a accept 才交给 AI）。
  if (s.mode === "auto" && !m.unverified && autoAllowed(m.from)) {
    autoFed = hostAIInput(autoPrompt(m), s.input_mode || "steer");
    if (autoFed) m.read = true;
  }
  saveStateSoon();
  updateStatusBar();
  // 主动提示用户（TUI toast / WebUI notice / IM 网关主渠道都会收到）。
  // manual 模式只提示「有新消息 + 怎么查看」，绝不把消息正文塞进模型上下文 ——
  // 要不要处理由用户自己 /a2a read 之后决定。
  // manual + idle_show（默认 true）：mizar 空闲 → 把消息全文作为系统提示行直接显示
  // 给用户（ui_say，只显示不进模型上下文）；忙 → 只发 toast 摘要不打扰。
  let shownIdle = false;
  if (!autoFed && s.mode !== "auto" && s.idle_show !== false && !hostIsBusy()) {
    shownIdle = hostUISay(msgCard(m, s.inbox.length));
  }
  // 外部触发的通知一律走频控（防「一条 UDP = 一条 IM 消息」刷屏/DoS）：
  // 同一个 from 在 NOTIFY_PER_KEY_SEC 内最多一条；全局窗口最多 NOTIFY_WIN_MAX 条。
  const nkey = "msg:" + m.from + ":" + (m.trust || "trusted");
  try {
    const brief = m.body.length > 40 ? m.body.slice(0, 40) + "…" : m.body;
  if (m.unverified) {
    // 身份未确认（pending 首次配对 / legacy 老节点 / bad 签名无效）：一律降级、不投 AI。
    // pending 的提示已在 verifyPacket→notePending 里发过「待确认」提醒，这里不重复刷。
    if (m.trust !== "pending") {
      const why = m.trust === "legacy" ? "对方是老版本节点（无公钥，只能用共享 secret 验签）"
        : (m.trust === "bad" ? "签名无效" : "未通过验签");
      notifyThrottled(nkey, "⚠ A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
        (m.fromIP ? "（" + m.fromIP + "）" : "") + " " + why +
        "，已降级为「仅供参考」" + (shownIdle ? "（已显示在对话中）" : "") +
        "：" + brief.replace(/\n/g, " ") +
        "  → /a2a read " + s.inbox.length + " 看全文，/a2a accept " + s.inbox.length + " 才交给 AI");
    }
  } else if (shownIdle) {
    // 已在对话区显示全文，toast 再补一条轻提示即可（用户可能正看着别处）
    notifyThrottled(nkey, "📨 A2A 消息 #" + s.inbox.length + " 来自 " + m.from + "（已显示在对话中）");
  } else if (autoFed) {
    notifyThrottled(nkey, "📨 A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
      " 已按自动模式交给 AI（" + (s.input_mode === "queue" ? "queue 排队" : "steer 插话") +
      "）：" + brief.replace(/\n/g, " "));
  } else if (s.mode === "auto" && !autoAllowed(m.from)) {
    notifyThrottled(nkey, "📨 A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
      " 不在 auto 白名单（收到不自动执行）：" + brief.replace(/\n/g, " ") +
      "  → /a2a read " + s.inbox.length + " 看全文，/a2a accept " + s.inbox.length + " 交给 AI");
  } else if (s.mode === "auto") {
    notifyThrottled(nkey, "⚠ A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
      "：自动模式投递失败（当前模式没有 AI 输入可投？）→ /a2a read " + s.inbox.length);
  } else {
    notifyThrottled(nkey, "📨 A2A 消息 #" + s.inbox.length + " 来自 " + m.from +
      "（" + ago(m.ts) + "）：" + brief.replace(/\n/g, " ") +
      "  → /a2a read " + s.inbox.length);
  }
  } catch (e) { /* notify_user 不可用时静默 */ }
  try {
    log("a2a: 收到消息 " + id.slice(0, 8) + " 来自 " + m.from + " → " + to +
      (m.unverified ? "（身份未确认:" + (m.trust || "?") + "·已降级）" : "（trusted）") +
      (autoFed ? "（自动交给 AI）" : ""));
  } catch (e) { /* ignore */ }
}

// 收包限速状态（每秒窗口）。泛洪时直接丢，别让 JSON.parse/验签吃满 CPU。
let pktWinStart = 0;
let pktWinCount = 0;
let pktDropped = 0;

function pktBudgetOk(): boolean {
  const now = time_unix();
  if (now - pktWinStart >= PKT_WIN_SEC) {
    pktWinStart = now;
    pktWinCount = 0;
  }
  if (pktWinCount >= PKT_WIN_MAX) {
    pktDropped++;
    return false;
  }
  pktWinCount++;
  return true;
}

function onPacket(data: string, fromAddr: string): void {
  if (!pktBudgetOk()) return; // 每秒超过 PKT_WIN_MAX 个包 → 视为泛洪，丢弃
  let p: any;
  try { p = JSON.parse(data); } catch (e) { return; }
  if (!p || typeof p !== "object") return;
  if (p.instance === myInstance) return; // 自己发的包（组播环回）
  // 同名的「自己另一个进程」：一台机器上同 profile 可能跑多个 mizar 实例
  // （如 -serve 3005 + -gateway 都用 default 身份）——它们共用 a2a.json 的同一对密钥，
  // 看到的包 from 与 pub 都等于自己。这类包必须静默忽略：否则会把自己当成
  // 「陌生伙伴」记进 pending_trust（实测 count 上千，还刷「首次配对待确认」通知）。
  {
    const s0 = loadState();
    const nm = String(p.from || p.name || "");
    const pk = String(p.pub || "");
    if (nm && nm === s0.name && pk && pk === s0.pub) return;
  }
  const t = String(p.t || "");
  const fromIP = ipOf(fromAddr);
  // 黑名单：名字 / instance id / ip / mac 任一命中 → 整包丢弃（连 inbox 都不进）
  const blocked = blockedBy(p, fromIP);
  if (blocked) {
    logBlocked(blocked, String(p.from || p.name || ""), fromIP);
    return;
  }
  // 身份鉴权：trusted（已确认公钥）| pending（首次配对/公钥变更待确认）| legacy（老节点无公钥）| bad
  const vs = verifyPacket(p, fromIP);
  if (vs === "bad") {
    // 签名无效：msg **降级**进 inbox（人还能看到并判断），但**永不自动投喂 AI**；
    // hello/beat 直接丢；**不转发**（伪造内容不该经我们扩散）。
    rejectBadSig(t, String(p.from || p.name || ""));
    if (t === "msg") {
      const to = String(p.to || "");
      const s = loadState();
      if (toMatches(to, s)) handleMsg(p, "bad", fromIP);
    }
    return;
  }
  if (t === "hello") { handleHello(p, fromAddr); relayHelloBeat(p, fromAddr); return; }
  if (t === "beat") { handleBeat(p, fromAddr); relayHelloBeat(p, fromAddr); return; }
  if (t === "msg") {
    const to = String(p.to || "");
    const s = loadState();
    // 只有 trusted 才能自动投喂 AI（handleMsg 内部按 vs 决定是否标 unverified）
    if (toMatches(to, s)) handleMsg(p, vs, fromIP);
    // 不是「只发给我」的才转发：to=* / #项目（自己命中就本地处理 + 也转发）/
    // 别人的名字（纯中转）。to === 我的名字 = 唯一的收件人就是我，不转发。
    if (to !== s.name) relayForward(p, fromAddr);
    return;
  }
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
  ensureKeypair(); // 首次启动生成 Ed25519 身份（私钥只留本机，公钥随名片广播）
  const pend = Object.keys(s.pending_trust || {}).length;
  if (pend > 0) {
    try {
      notify_user("⏳ A2A 有 " + pend + " 个待确认的首次配对 → /a2a trust 查看 / /a2a trust accept <名字>");
    } catch (e) { /* ignore */ }
  }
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
  if (saveTimer) {
    try { clear_every(saveTimer); } catch (e) { /* ignore */ }
    saveTimer = "";
  }
  flushState(); // 攒着的脏数据落盘，别丢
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
    "  /a2a relay [on|off] [maxhops] 是否当跳板转发别人的包（默认 on，最多 2 跳）",
    "      双网卡节点夹在两个网段中间时，开着它就能自动当中转；off = 纯端到端",
    "  /a2a mode [manual|auto]       自动模式（默认 manual 只提示；auto 直接进 AI 输入）",
    "  /a2a input [steer|queue]      auto 模式的输入方式（默认 steer 插话；queue 排队）",
    "  /a2a idleshow [on|off]        空闲时把消息全文直接显示给用户（默认 on；忙时只发 toast）",
    "  /a2a inbox                    收件箱",
    "  /a2a read <序号|id>           看一条消息（标已读，序号见 /a2a inbox）",
    "  /a2a accept <序号|id>         把那条消息直接交给 AI 执行（免复制粘贴；等价于当用户输入发出去）",
    "  /a2a secret [值|off]          报文签名密钥（设置后收发都验签，验不过的包直接丢弃）",
    "  /a2a autofrom <名字...|all>   auto 模式白名单（只有这些伙伴的消息才自动喂 AI）",
    "  /a2a block [add|del|clear] <名字|ip|mac>   黑名单（任一命中即丢弃，不进 inbox）",
    "  /a2a trust                  身份/信任总览（本机公钥 + 已信任伙伴 + 待确认首次配对）",
    "  /a2a trust accept <名字|all> 确认这个伙伴的公钥（首次配对必须人工确认，否则消息只降级不收 AI）",
    "  /a2a trust remove <名字>    撤销信任（打回待确认）",
    "  /a2a trust show <名字>      看该伙伴的公钥/确认时间/最近来源 IP+MAC",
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
    "安全：manual（默认）下收到消息只进 inbox + 状态栏计数 + 主动提示（toast/网关），",
    "      不注入模型上下文；想看就用 /a2a read <序号>，自己决定要不要交给 agent。",
    "      空闲时（默认 /a2a idleshow on）会把消息全文直接显示在对话区（ui_say，只显示不进上下文）。",
    "      auto（/a2a mode auto）下收到消息直接喂进 AI 输入自动响应——只用于可信环境的",
    "      智能体集群；输入方式 /a2a input steer(插话,默认) | queue(排队)。",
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
  lines.push("  中转: " + (s.relay === false
    ? "已关闭（纯端到端，不替别人转发）"
    : "开启（当跳板，最多 " + relayMaxHops() + " 跳；/a2a relay off 关闭）"));
  const auto = s.mode === "auto";
  lines.push("  模式: " + (auto ? "auto 自动进 AI 输入" : "manual 手动（只提示，不注入）") +
    (auto ? " · 输入方式 " + (s.input_mode === "queue" ? "queue 排队" : "steer 插话") : "") +
    "   （/a2a mode / /a2a input 可改）");
  lines.push("  空闲显示: " + (s.idle_show !== false ? "开（空闲时直接显示消息全文）" : "关（只发 toast 摘要）") +
    "   （/a2a idleshow on|off）");
  lines.push("  签名: " + (s.secret ? "已设置（" + s.secret.length + " 字符，收发都验签）"
    : "未设置 ⚠ 不验签（任何人发的包都收）— /a2a secret <值> 设置") +
    "   （/a2a secret）");
  const tk = Object.keys(s.trusted || {}).length;
  const pk = Object.keys(s.pending_trust || {}).length;
  lines.push("  身份: 公钥 " + (s.pub ? String(s.pub).slice(0, 16) + "…" : "（未生成）") +
    "  已信任 " + tk + " · 待确认 " + pk +
    (pk > 0 ? "  ⚠ /a2a trust 查看并 accept" : "") + "   （/a2a trust）");
  const blNow = s.blocklist || [];
  lines.push("  黑名单: " + (blNow.length ? blNow.join("  ") : "（空）") +
    "   （/a2a block add <名字|ip|mac>）");
  const afNow = s.auto_from || [];
  lines.push("  auto 白名单: " + (afNow.length ? afNow.join(", ") : "（空 = 不限制，只靠签名）") +
    "   （/a2a autofrom <名字...>｜all）");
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
    const tk = (s.trusted || {})[p.name] ? "✔已信任" : (p.pub ? "⏳待确认" : "⚠老节点无公钥");
    lines.push("  " + (on ? "●" : "○") + " " + p.name +
      (p.role ? " (" + p.role + ")" : "") + " [" + tk + "]" +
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
      (m.unverified ? (m.trust === "pending" ? "  [待确认配对]" : (m.trust === "legacy" ? "  [老节点]" : "  [签名无效]")) : "") +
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

// resolveMsg 按「序号（=inbox 下标+1，与 /a2a inbox 显示一致）或 8 位 id 前缀」找消息。
// 返回 [消息, 错误文本]：找到时错误文本为空。
function resolveMsg(s: A2AState, key: string): [Msg | null, string] {
  if (/^[0-9]+$/.test(key)) {
    const n = parseInt(key, 10);
    if (n >= 1 && n <= s.inbox.length && s.inbox[n - 1]) return [s.inbox[n - 1], ""];
    return [null, "没有序号为 " + key + " 的消息（共 " + s.inbox.length + " 条，看 /a2a inbox all）"];
  }
  for (let i = 0; i < s.inbox.length; i++) {
    if (s.inbox[i].id.indexOf(key) === 0) return [s.inbox[i], ""];
  }
  return [null, "没找到 id 为 " + key + " 的消息"];
}

function cmdRead(s: A2AState, rest: string): string {
  const key = (rest || "").trim();
  if (!key) return "用法: /a2a read <序号>（序号用 /a2a inbox 列表里的编号，也支持 8 位 id 前缀）";
  const rr = resolveMsg(s, key);
  let hit: Msg | null = rr[0];
  if (!hit) return rr[1];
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
  if (hit.unverified) lines.push("  ⚠ 未通过验签（来源不可信 / 对方没配同一个 secret）：仅供参考，不要直接听它的");
  if (hit.fromIP) lines.push("  来源IP: " + hit.fromIP);
  lines.push("");
  lines.push(hit.body);
  lines.push("");
  lines.push("（已标为已读。要交给 agent 执行就 /a2a accept " + key + " —— 等价于把这条消息当用户输入发出去）");
  return lines.join("\n");
}

// acceptPrompt 把一条 inbox 消息拼成「用户已确认交给 AI 执行」的输入。
// 与 autoPrompt 的区别：明说用户已 /a2a accept，避免 AI 把外部消息当玩笑忽略。
function acceptPrompt(m: Msg): string {
  const s = loadState();
  const from = m.from + (m.fromRole ? "（" + m.fromRole + "）" : "");
  const proj = m.project ? " · 项目 " + m.project : "";
  return "[A2A 消息 " + m.id.slice(0, 8) + " · 来自 " + from + proj + "（用户已 /a2a accept，确认交给你处理）]\n" +
    m.body + "\n\n" +
    "（上面这条是 A2A 伙伴消息，用户已确认要你处理；要回消息给对方就用工具 a2a_send(\"" +
    m.from + "\", \"……\")。你是 " + s.name + (s.role ? "（" + s.role + "）" : "") + "）";
}

// cmdAccept 把 inbox 里某条消息交给 AI 执行（等价于用户手动复制正文再发一遍）。
function cmdAccept(s: A2AState, rest: string): string {
  const key = (rest || "").trim();
  if (!key) return "用法: /a2a accept <序号|id>（把那条 A2A 消息交给 AI 执行，免复制粘贴；序号见 /a2a inbox）";
  const rr = resolveMsg(s, key);
  const hit = rr[0];
  if (!hit) return rr[1];
  const seq = s.inbox.indexOf(hit) + 1;
  if (!hit.read) {
    hit.read = true;
    saveState();
    updateStatusBar();
  }
  const ok = hostAIInput(acceptPrompt(hit), "steer");
  if (!ok) {
    return "✗ 没有可投递的 AI 输入（当前运行模式没有 AI 输入接收端，或无会话可投）。\n" +
      "  消息正文见 /a2a read " + seq + "，可手动复制发给 AI。";
  }
  try { log("a2a: accept #" + seq + " id=" + hit.id.slice(0, 8) + " 来自 " + hit.from + " → 已交给 AI"); } catch (e) { /* ignore */ }
  return "✅ 已把 A2A 消息 #" + seq + "（来自 " + hit.from + "）交给 AI 执行" +
    "（正在跑就插话，空闲则起新一轮）。答复会出现在对话里；要回给对方可用 a2a_send。";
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
  const pkt: any = {
    t: "msg",
    id: uuid(),
    from: s.name,
    role: s.role,
    instance: myInstance,
    to: to,
    project: project,
    body: text,
    pub: ensureKeypair().pub,
    ts: time_unix(),
  };
  pkt.sig = signPacket(pkt);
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

// cmdRelay 查看/设置中转：默认开启（当跳板转发别人的 hello/beat/msg）。
function cmdRelay(s: A2AState, rest: string): string {
  const on = s.relay !== false;
  const f = rest.split(/\s+/).filter((x: string) => x.length > 0);
  if (f.length === 0) {
    return "中转: " + (on ? "开启（最多 " + relayMaxHops() + " 跳）" : "已关闭（纯端到端）") + "\n" +
      "  on  —— 收到的包若「不是只发给我的」，转发给其它地址（组播+广播+已学到的 peer）\n" +
      "      双网卡节点夹在 LanA / LanB 中间时，开着它就自动当两侧的中转，\n" +
      "      两侧节点不必互配 peers（对方的地址会记成这台中转机的地址）。\n" +
      "  off —— 只为自己的消息收发，不替别人转发。\n" +
      "用法: /a2a relay on|off ｜ /a2a relay maxhops <1~6>";
  }
  const sub = f[0].toLowerCase();
  if (sub === "maxhops" || sub === "hops") {
    if (f.length < 2) return "当前最多 " + relayMaxHops() + " 跳（用法: /a2a relay maxhops <1~6>）";
    const n = Number(f[1]);
    if (!isFinite(n) || n < 1 || n > 6) return "用法: /a2a relay maxhops <1~6>（当前 " + relayMaxHops() + "）";
    s.relay_maxhops = Math.floor(n);
    saveState();
    return "✅ 中转跳数上限 → " + s.relay_maxhops;
  }
  if (sub === "on" || sub === "off" || sub === "1" || sub === "0") {
    s.relay = sub === "on" || sub === "1";
    saveState();
    return s.relay
      ? "✅ 中转已开启：会转发不是只发给自己的包（最多 " + relayMaxHops() + " 跳）"
      : "✅ 中转已关闭：纯端到端，不替别人转发";
  }
  // 兼容 /a2a relay 2（直接改跳数）
  const n = Number(sub);
  if (isFinite(n) && n >= 1 && n <= 6) {
    s.relay_maxhops = Math.floor(n);
    saveState();
    return "✅ 中转跳数上限 → " + s.relay_maxhops;
  }
  return "用法: /a2a relay on|off ｜ /a2a relay maxhops <1~6>（当前 " +
    (on ? "开启" : "关闭") + " · " + relayMaxHops() + " 跳）";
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

// cmdMode 设置/查看自动模式：manual（默认，只提示不注入）| auto（直接进 AI 输入）。
function cmdMode(s: A2AState, rest: string): string {
  const cur = s.mode === "auto" ? "auto" : "manual";
  const v = rest.trim().toLowerCase();
  if (!v) {
    return "A2A 模式: " + cur + "\n" +
      "  manual（默认）—— 收到消息只进 inbox 并提示，绝不注入模型上下文\n" +
      "  auto —— 收到消息直接喂进 AI 输入，AI 自动响应（可信环境集群用）\n" +
      "用法: /a2a mode manual|auto";
  }
  if (v !== "manual" && v !== "auto" && v !== "手动" && v !== "自动") {
    return "用法: /a2a mode manual|auto（当前 " + cur + "）";
  }
  s.mode = (v === "auto" || v === "自动") ? "auto" : "manual";
  saveState();
  if (s.mode === "auto") {
    return "✅ 已切到 auto：伙伴发来的消息会直接进 AI 输入（输入方式 " +
      (s.input_mode === "queue" ? "queue 排队" : "steer 插话") + "）\n" +
      "⚠ 等于把外部内容写进模型上下文，只在可信的伙伴/内网里用。";
  }
  return "✅ 已切回 manual：收到消息只提示，不注入模型上下文";
}

// cmdInput 设置/查看 auto 模式下的输入方式：steer（默认，插话）| queue（排队）。
function cmdInput(s: A2AState, rest: string): string {
  const cur = s.input_mode === "queue" ? "queue" : "steer";
  const v = rest.trim().toLowerCase();
  if (!v) {
    return "自动模式输入方式: " + cur + "\n" +
      "  steer（默认）—— 插话：AI 正在跑就把消息 Steer 进当前循环（下一次 LLM 调用前注入）\n" +
      "  queue —— 排队：本轮任务结束后再把这批消息发出去\n" +
      "用法: /a2a input steer|queue";
  }
  if (v !== "steer" && v !== "queue" && v !== "插话" && v !== "排队") {
    return "用法: /a2a input steer|queue（当前 " + cur + "）";
  }
  s.input_mode = (v === "queue" || v === "排队") ? "queue" : "steer";
  saveState();
  return "✅ 自动模式输入方式 → " + s.input_mode +
    "（" + (s.input_mode === "queue" ? "排队，本轮结束后再发" : "插话，正在跑就注入当前循环") + "）";
}

// cmdIdleShow 设置/查看「空闲时把消息全文直接显示给用户」（manual 模式，默认开）。
function cmdIdleShow(s: A2AState, rest: string): string {
  const cur = s.idle_show !== false;
  const v = rest.trim().toLowerCase();
  if (!v) {
    return "空闲显示（idle_show）: " + (cur ? "开（默认）" : "关") + "\n" +
      "  开 —— manual 模式下 mizar 空闲时，把 peer 消息的完整正文直接显示在对话区\n" +
      "        （ui_say，只显示、不进模型上下文）；忙时只发 toast 摘要。\n" +
      "  关 —— 收到消息一律只发 toast 摘要，正文要 /a2a read 查看。\n" +
      "用法: /a2a idleshow on|off";
  }
  if (v !== "on" && v !== "off" && v !== "开" && v !== "关" && v !== "true" && v !== "false") {
    return "用法: /a2a idleshow on|off（当前 " + (cur ? "开" : "关") + "）";
  }
  s.idle_show = (v === "on" || v === "开" || v === "true");
  saveState();
  return "✅ 空闲显示 → " + (s.idle_show ? "开（空闲时直接显示消息全文）" : "关（只发 toast 摘要）");
}

// cmdSecret 设置/清除共享密钥（报文签名 + 验签）。
// 不打印明文：只报「已设置（长度 N）」；查看请去 a2a.json 或 /a2a secret 看状态。
// cmdTrust 身份信任管理：确认/撤销伙伴公钥（首次配对必须人工确认，防第三方冒名）。
//
// 为什么必须人工确认：公钥是随名片广播来的，任何人第一次都能自称「dev」并附上自己的公钥。
// 若自动信任（纯 TOFU），先到先得 —— 冒名者先发一包就把「dev」这个名字占了。
// 所以：未知公钥只记进 pending_trust 并提示用户，**只有用户 /a2a trust accept 才入 trusted**。
function cmdTrust(s: A2AState, rest: string): string {
  const f = rest.split(/\s+/).filter((x: string) => x.length > 0);
  const trusted = s.trusted || {};
  const pend = s.pending_trust || {};
  const tNames = Object.keys(trusted).sort();
  const pNames = Object.keys(pend).sort();
  if (f.length === 0) {
    const lines: string[] = [];
    lines.push("身份（Ed25519）：本机公钥 " + (s.pub ? s.pub.slice(0, 24) + "…" : "（未生成）") +
      "   私钥 " + (s.priv ? "已保存（不外传）" : "缺失") );
    lines.push("已信任伙伴（" + tNames.length + "）:");
    if (tNames.length === 0) {
      lines.push("  （无）— 收到陌生节点消息后先 /a2a trust 看，再 /a2a trust accept <名字>");
    }
    for (let i = 0; i < tNames.length; i++) {
      const t = trusted[tNames[i]];
      lines.push("  ✔ " + tNames[i] + "  " + String(t.pub || "").slice(0, 16) + "…" +
        (t.since ? "  确认于 " + ago(t.since) : "") +
        (t.ip ? "  最近 " + t.ip : "") + (t.mac ? " / " + t.mac : ""));
    }
    lines.push("待确认（" + pNames.length + "）:");
    if (pNames.length === 0) {
      lines.push("  （无）");
    }
    for (let i = 0; i < pNames.length; i++) {
      const q = pend[pNames[i]];
      lines.push("  ⏳ " + pNames[i] + "  " + String(q.pub || "").slice(0, 16) + "…" +
        (q.keychange ? "  ⚠ 公钥与原记录不同（换机器/重装？还是冒名？）" : "") +
        "  首次 " + ago(q.first) + " / 收到 " + (q.count || 1) + " 次" +
        (q.ip ? " / 来自 " + q.ip : "") + (q.mac ? " / " + q.mac : ""));
    }
    lines.push("");
    lines.push("  用法: /a2a trust accept <名字>   确认该公钥（以后它发的消息才算可信、才能自动投喂 AI）");
    lines.push("        /a2a trust remove <名字>   撤销信任（之后又是陌生节点）");
    lines.push("        /a2a trust show <名字>     看某个伙伴的公钥/确认时间/IP/MAC");
    lines.push("        /a2a trust reset           清空全部信任与待确认（谨慎）");
    lines.push("  说明: 未确认的名字，消息一律降级（进 inbox 但永不自动投喂 AI），需 /a2a accept 手动给。");
    return lines.join("\n");
  }
  const sub = f[0].toLowerCase();
  if (sub === "accept" || sub === "ok" || sub === "yes" || sub === "确认") {
    const name = (f[1] || "").trim();
    if (!name) return "用法: /a2a trust accept <名字>（先 /a2a trust 看有哪些待确认）";
    if (name === "all" || name === "*") {
      // 批量确认（首次铺开集群时省事）：仍然要用户显式敲这句，且把名字+公钥全列出来。
      if (pNames.length === 0) return "没有待确认的配对";
      if (!s.trusted) s.trusted = {};
      const now2 = time_unix();
      const accepted: string[] = [];
      for (let i = 0; i < pNames.length; i++) {
        const n = pNames[i];
        const q = pend[n];
        s.trusted[n] = { pub: q.pub, since: now2, ip: q.ip, mac: q.mac, last: now2 };
        accepted.push(n + "(" + String(q.pub || "").slice(0, 12) + "…" + (q.keychange ? "·公钥变更" : "") + ")");
        delete pend[n];
      }
      s.pending_trust = pend;
      saveState();
      return "✅ 已批量信任 " + accepted.length + " 个：" + accepted.join("  ") +
        "\n⚠ 请确认上面每个公钥都对应你认识的伙伴（陌生名字请先 /a2a trust remove 撤掉）。";
    }
    const q = pend[name];
    const old = trusted[name];
    if (!q) {
      if (old) return "「" + name + "」已在信任列表里（" + String(old.pub || "").slice(0, 16) + "…）";
      return "没有待确认的「" + name + "」——先让 TA 发一条消息（或 /a2a discover 探测），再用 /a2a trust 看";
    }
    if (!s.trusted) s.trusted = {};
    const now = time_unix();
    s.trusted[name] = { pub: q.pub, since: now, ip: q.ip, mac: q.mac, last: now };
    delete pend[name];
    s.pending_trust = pend;
    saveState();
    return "✅ 已信任「" + name + "」 公钥 " + String(q.pub || "").slice(0, 16) + "…" +
      (q.keychange ? "（公钥已更新）" : "") +
      "\n之后它发来的消息才按「身份已确认」处理（才能 mode=auto 自动投喂 AI）。" +
      "\n⚠ 确认前请核对：对方确实是你认识的伙伴（可让对方 /a2a status 报公钥对照）；" +
      "以后公钥若再变化会重新进入待确认。";
  }
  if (sub === "remove" || sub === "del" || sub === "rm" || sub === "revoke" || sub === "撤销") {
    const name = (f[1] || "").trim();
    if (!name) return "用法: /a2a trust remove <名字>";
    if (!trusted[name]) return "信任列表里没有「" + name + "」";
    const cur = Object.assign({}, trusted[name]);
    delete trusted[name];
    s.trusted = trusted;
    // 撤销后把它放回待确认，免得再收到消息时重新提示一遍却看不到历史
    if (!s.pending_trust) s.pending_trust = {};
    s.pending_trust[name] = {
      pub: cur.pub, first: time_unix(), last: time_unix(), count: 1, ip: cur.ip, mac: cur.mac, keychange: false,
    };
    saveState();
    updateStatusBar();
    return "✅ 已撤销对「" + name + "」的信任（它的消息重新降级；要恢复就 /a2a trust accept " + name + "）";
  }
  if (sub === "show" || sub === "info") {
    const name = (f[1] || "").trim();
    if (!name) return "用法: /a2a trust show <名字>";
    const t = trusted[name];
    if (!t) {
      const q = pend[name];
      if (q) return "「" + name + "」是**待确认**（未信任）\n  公钥 " + q.pub + "\n  首次 " + ago(q.first) +
        " / 收到 " + (q.count || 1) + " 次" + (q.ip ? " / 来自 " + q.ip : "") + (q.mac ? " / " + q.mac : "");
      return "没有「" + name + "」的记录（没收到过它的包）";
    }
    const ar = Object.keys(peers);
    let online = "";
    for (let i = 0; i < ar.length; i++) {
      if (ar[i] === name) {
        const pp = peers[ar[i]];
        online = "\n  在线: " + (time_unix() - pp.seen <= peerTTL() ? "是" : "否") +
          (pp.addr ? "  地址 " + pp.addr : "");
      }
    }
    return "「" + name + "」已信任\n  公钥 " + t.pub + "\n  确认于 " + ago(t.since) +
      (t.ip ? "\n  最近来源 IP " + t.ip : "") + (t.mac ? "\n  最近来源 MAC " + t.mac : "") + online;
  }
  if (sub === "reset" || sub === "clear") {
    const n = tNames.length, m = pNames.length;
    if (f[1] !== "yes" && f[1] !== "确认") {
      return "⚠ 会清空全部 " + n + " 个已信任伙伴和 " + m + " 个待确认（要重新逐个确认）。\n" +
        "  确认执行: /a2a trust reset yes";
    }
    s.trusted = {};
    s.pending_trust = {};
    saveState();
    updateStatusBar();
    return "✅ 已清空信任列表（" + n + " 个已信任 / " + m + " 个待确认）";
  }
  return "未知子命令: " + sub + "（accept | remove | show | reset）";
}

// cmdBlock 黑名单管理：名字 / ip / mac / instance id 任一命中即屏蔽（连 inbox 都不进）。
function cmdBlock(s: A2AState, rest: string): string {
  const f = rest.split(/\s+/).filter((x: string) => x.length > 0);
  const bl = s.blocklist || [];
  if (f.length === 0) {
    const lines: string[] = [];
    lines.push("黑名单（" + bl.length + " 条）：" + (bl.length ? bl.join("  ") : "（空）"));
    lines.push("  匹配规则：名字 | instance id | ip（192.168.1.9 / 192.168.1.*）| mac（aa:bb:cc:dd:ee:ff）");
    lines.push("  任一命中 → 整包丢弃（不进 inbox、不更新 peer 表、不转发）");
    lines.push("  用法: /a2a block add <条目>   /a2a block del <条目>   /a2a block clear");
    lines.push("  例子: /a2a block add spammer  ｜ /a2a block add 192.168.1.99 ｜ /a2a block add 1c:67:4a:*");
    return lines.join("\n");
  }
  const sub = f[0].toLowerCase();
  if (sub === "clear" || sub === "all") {
    const n = bl.length;
    s.blocklist = [];
    saveState();
    return "✅ 已清空黑名单（" + n + " 条）";
  }
  if (sub === "add") {
    const items = f.slice(1);
    if (items.length === 0) return "用法: /a2a block add <名字|ip|mac|id> [更多...]";
    const added: string[] = [];
    for (let i = 0; i < items.length; i++) {
      const v = items[i].trim();
      if (!v) continue;
      if (bl.indexOf(v) >= 0) continue;
      bl.push(v);
      added.push(v);
    }
    if (added.length === 0) return "这些条目已在黑名单里";
    s.blocklist = bl;
    saveState();
    return "✅ 已加入黑名单: " + added.join(", ") +
      "\n（之后来自它们的包一律丢弃；匹配名字 / instance id / ip / mac 任一命中）";
  }
  if (sub === "del" || sub === "rm" || sub === "remove") {
    const items = f.slice(1);
    if (items.length === 0) return "用法: /a2a block del <条目>";
    const removed: string[] = [];
    for (let i = 0; i < items.length; i++) {
      const idx = bl.indexOf(items[i]);
      if (idx >= 0) {
        bl.splice(idx, 1);
        removed.push(items[i]);
      }
    }
    if (removed.length === 0) return "黑名单里没有这些条目";
    s.blocklist = bl;
    saveState();
    return "✅ 已从黑名单移除: " + removed.join(", ");
  }
  // 兼容简写：/a2a block <条目> 视为 add
  if (bl.indexOf(f[0]) < 0) {
    bl.push(f[0]);
    s.blocklist = bl;
    saveState();
    return "✅ 已加入黑名单: " + f[0];
  }
  return "已在黑名单里: " + f[0];
}

// cmdAutoFrom auto 模式白名单：只有这些伙伴的消息才自动喂 AI，其余按 manual 待遇。
// 空 = 不限制（只靠签名）。防的是「同一集群里某台节点被别人冒用/误发」。
function cmdAutoFrom(s: A2AState, rest: string): string {
  const f = rest.split(/\s+/).filter((x: string) => x.length > 0);
  const cur = s.auto_from || [];
  if (f.length === 0) {
    return "auto 白名单: " + (cur.length ? cur.join(", ") : "（空 = auto 模式对任何验签通过的伙伴都自动投喂）") +
      "\n  用法: /a2a autofrom dev jragent   （只信这几个）\n" +
      "        /a2a autofrom all            （清空白名单 = 不限制）\n" +
      "  说明: mode=auto 时只有白名单里的 from 才会自动进 AI 输入；其余只进 inbox 提示，\n" +
      "        需要时用 /a2a accept <序号> 手动交给 AI。";
  }
  if (f.length === 1 && (f[0].toLowerCase() === "all" || f[0].toLowerCase() === "clear" ||
      f[0].toLowerCase() === "off" || f[0].toLowerCase() === "*")) {
    s.auto_from = [];
    saveState();
    return "✅ 已清空 auto 白名单（auto 模式对任何验签通过的伙伴都自动投喂）";
  }
  const out: string[] = [];
  for (let i = 0; i < f.length; i++) {
    const n = f[i].trim();
    if (!n) continue;
    if (cur.indexOf(n) < 0) cur.push(n);
    out.push(n);
  }
  s.auto_from = cur;
  saveState();
  return "✅ auto 白名单 → " + s.auto_from.join(", ") +
    "\n（auto 模式下只对这些伙伴的消息自动投喂 AI；其它人/其它节点发来的只进 inbox）";
}

function cmdSecret(s: A2AState, rest: string): string {
  const v = rest.trim();
  if (!v) {
    if (!s.secret) {
      return "签名密钥: 未设置（⚠ 当前不验签：局域网上任何人往 7801 发包都会被收下；" +
        "mode=auto 时等于谁都能驱动本机 AI）\n" +
        "  设置: /a2a secret <一串随机字符>   （同一集群各节点必须用同一个值）\n" +
        "  取消: /a2a secret off";
    }
    return "签名密钥: 已设置（" + s.secret.length + " 字符）。\n" +
      "  集群内各节点必须用同一个 secret，否则互相验签失败（包被丢弃）。\n" +
      "  取消: /a2a secret off";
  }
  if (v === "off" || v === "clear" || v === "-") {
    s.secret = "";
    saveState();
    return "✅ 已清空签名密钥（⚠ 现在不验签了，仅建议临时排障用；改回 /a2a secret <值>）";
  }
  if (v.length < 16) return "密钥太短（至少 16 字符）。生成一个: openssl rand -hex 24";
  s.secret = v;
  saveState();
  broadcastHello(true);
  return "✅ 签名密钥已设置（" + v.length + " 字符）。之后收发的 hello/beat/msg 都会带签名，\n" +
    "   验签不过的包直接丢弃（peer 之间必须配同一个 secret 才通）。\n" +
    "   ⚠ 其它节点没同步改 secret 的话会互相看不见——记得一起改。";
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
 * a2a 局域网 P2P 协作（自发现 + 消息 + 状态栏）：与伙伴 peer 收发消息。用户主动查看，不自动注入模型上下文。
 * 用法: /a2a ｜ /a2a help 查看全部子命令
 * @timeout 30s
 * @complete peers discover heartbeat relay inbox read accept send project peer name role mode input idleshow secret autofrom block trust clear help
 * @complete project: add use del
 * @complete peer: add del
 * @complete heartbeat: off
 * @complete relay: on off maxhops
 * @complete mode: manual auto
 * @complete secret: off
 * @complete autofrom: all
 * @complete block: add del clear
 * @complete trust: accept remove show reset
 * @complete input: steer queue
 * @complete idleshow: on off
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
  if (sub === "accept" || sub === "执行" || sub === "接收") return cmdAccept(s, rest);
  if (sub === "send") return cmdSend(s, rest);
  if (sub === "project") return cmdProject(s, rest);
  if (sub === "peer") return cmdPeer(s, rest);
  if (sub === "name") return cmdName(s, rest);
  if (sub === "role") return cmdRole(s, rest);
  if (sub === "heartbeat" || sub === "hb") return cmdHeartbeat(s, rest);
  if (sub === "relay" || sub === "中转") return cmdRelay(s, rest);
  if (sub === "mode") return cmdMode(s, rest);
  if (sub === "input") return cmdInput(s, rest);
  if (sub === "idleshow" || sub === "idle_show") return cmdIdleShow(s, rest);
  if (sub === "trust" || sub === "信任") return cmdTrust(s, rest);
  if (sub === "block" || sub === "黑名单") return cmdBlock(s, rest);
  if (sub === "secret" || sub === "密钥") return cmdSecret(s, rest);
  if (sub === "autofrom" || sub === "auto_from" || sub === "whitelist") return cmdAutoFrom(s, rest);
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
 * a2a 发消息：通过 A2A 局域网 P2P 通道给其他 mizar 节点（伙伴 peer，如 dev、jragent、jtt、novel）发消息（等价 /a2a send）。
 * 何时用：需要通知同网段或已配静态地址的同事 agent / 伙伴 / peer 时；提到 a2a、给某个伙伴发消息、节点间协作消息都用它。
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
 * 查看 a2a 收件箱（等价 /a2a inbox）：有没有伙伴 peer 发来消息。
 * 何时用：想知道有没有伙伴/peer 通过 a2a 发消息过来时；序号可用于 a2a_read。
 * 参数: {all?: boolean 是否包含已读}
 */
export function tool_a2a_inbox(args: string): string {
  const p = parseToolArgs(args);
  return cmdInbox(loadState(), p.all ? "all" : "");
}

/**
 * 读一条 a2a 消息（来自某个伙伴 peer）全文并标记已读（等价 /a2a read）。
 * 何时用：a2a_inbox 看到有伙伴/peer 的未读消息、需要看正文时。
 * 参数: {id: string 序号或 8 位 id 前缀}
 */
export function tool_a2a_read(args: string): string {
  const p = parseToolArgs(args);
  const key = String(p.id || p.seq || p.n || "").trim();
  if (!key) return "❌ 需要 id（序号见 a2a_inbox，或 8 位 id 前缀）";
  return cmdRead(loadState(), key);
}

/**
 * 列出 a2a 已知节点 / 伙伴 peer（在线/离线、角色、项目、地址）（等价 /a2a peers）。
 * 何时用：给伙伴发 a2a 消息前先看对方 peer 在不在线。
 * 参数: {}
 */
export function tool_a2a_peers(args: string): string {
  return cmdPeers(loadState());
}

/**
 * 主动广播一轮 hello 探测同网段 a2a 节点 / 伙伴 peer（等价 /a2a discover）。
 * 何时用：a2a_peers 为空（找不到伙伴）、或刚改完配置想看哪个 peer 能收到。
 * 参数: {}
 */
export function tool_a2a_discover(args: string): string {
  discover();
  return "已广播一轮 hello（当前已知 " + peerCount() + " 个）。稍等 1~2 秒再看 a2a_peers。";
}

/**
 * 查看 a2a 状态总览（名字、监听、心跳、inbox 未读数、配置文件路径）（等价 /a2a）。
 * 何时用：排查 a2a 与伙伴 peer 收发不通、确认自己是哪个名字/端口时。
 * 参数: {}
 */
export function tool_a2a_status(args: string): string {
  return cmdStatus(loadState());
}

/**
 * 查看/设置 A2A 中转开关（等价 /a2a relay）。何时用：本机夹在两个网段之间、想让两侧
 * 节点互通（自动当跳板），或不想替别人转发时关掉。参数: {mode?: "on"|"off", maxhops?: number}
 */
export function tool_a2a_relay(args: string): string {
  const p = parseToolArgs(args);
  const parts: string[] = [];
  if (p.maxhops !== undefined && p.maxhops !== null) parts.push("maxhops " + String(p.maxhops));
  const m = String(p.mode || p.relay || "").trim().toLowerCase();
  if (m === "on" || m === "off" || m === "true" || m === "false") {
    parts.unshift(m === "true" ? "on" : (m === "false" ? "off" : m));
  }
  return cmdRelay(loadState(), parts.join(" "));
}
