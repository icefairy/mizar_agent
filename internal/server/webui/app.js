"use strict";
// 开阳 Mizar Web UI —— Vue 3（全局构建，运行时是本地 embed 的 vendor/vue.global.prod.js，
// 不走 CDN、无构建步骤）。模板在 index.html 的 #root 里（in-DOM template），
// 状态与逻辑都在本文件。
(function () {
  const { createApp, reactive, ref, computed, watch, nextTick, toRefs } = Vue;

  // ==================== 纯函数工具（无状态） ====================

  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      // 引号也要转义：esc 的结果会被拼进 <img src="..."> / <a href="..."> 的属性值里，
      // 不转引号的话模型输出里的 `"` 就能跳出属性注入 onerror 之类（2026-12-30 审计）。
      .replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  }
  // safeURL 只放行站内相对路径与 http/https（拦 javascript: / data: 等可执行协议）。
  function safeURL(u) {
    const t = String(u == null ? "" : u).trim();
    if (!t) return "";
    if (/^(https?:)?\/\//i.test(t) || t.startsWith("/") || t.startsWith("./") || t.startsWith("#")) return t;
    return "";
  }
  // 会话最后活动时间：今天显示 HH:MM，昨天显示「昨天 HH:MM」，今年显示 M月D日，更早显示 YYYY-MM-DD。
  function fmtConvTime(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    const now = new Date();
    const p2 = (n) => String(n).padStart(2, "0");
    const hm = p2(d.getHours()) + ":" + p2(d.getMinutes());
    if (d.toDateString() === now.toDateString()) return hm;          // 今天
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (d.toDateString() === y.toDateString()) return "昨天 " + hm;   // 昨天
    if (d.getFullYear() === now.getFullYear()) return (d.getMonth() + 1) + "月" + d.getDate() + "日";
    return d.getFullYear() + "-" + p2(d.getMonth() + 1) + "-" + p2(d.getDate());
  }
  // 消息时间：RFC3339 → HH:MM（跨天带日期），解析失败则原样展示
  function fmtTs(ts) {
    if (!ts) return "";
    const d = new Date(ts);
    if (isNaN(d.getTime())) return String(ts);
    const pad = (n) => String(n).padStart(2, "0");
    const hm = pad(d.getHours()) + ":" + pad(d.getMinutes());
    const now = new Date();
    const sameDay = d.toDateString() === now.toDateString();
    return sameDay ? hm : (pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + " " + hm);
  }
  function fmtTok(v) {
    v = v || 0;
    if (v < 1000) return String(v);
    if (v < 1e6) return (v / 1000).toFixed(1) + "k";
    return (v / 1e6).toFixed(1) + "M";
  }
  function fmtSize(n) {
    if (n == null) return "";
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KB";
    return (n / 1024 / 1024).toFixed(1) + " MB";
  }
  function fmtBytes(n) {
    if (!n) return "0 B";
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KB";
    if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + " MB";
    return (n / 1024 / 1024 / 1024).toFixed(2) + " GB";
  }
  // 单行压缩：换行/多空格折叠，超长截断
  function compact(s, n) {
    const t = String(s == null ? "" : s).replace(/\s+/g, " ").trim();
    return t.length > n ? t.slice(0, n) + " …" : t;
  }
  function isImageName(name) {
    return /\.(png|jpe?g|gif|webp|bmp|svg)$/i.test(name || "");
  }
  function attachURL(conv, name) {
    return "/web/api/workspace/download?conversation_id=" + encodeURIComponent(conv) +
      "&name=" + encodeURIComponent(name) + "&inline=1";
  }
  function isMobile() { return window.matchMedia("(max-width: 720px)").matches; }
  function lsGet(k) { try { return localStorage.getItem(k); } catch (e) { return null; } }
  function lsSet(k, v) { try { localStorage.setItem(k, v); } catch (e) {} }

  // ==================== markdown ====================
  // 行内 markdown（输入已转义的纯文本）
  function inline(t) {
    let x = esc(t);
    x = x.replace(/`([^`]+)`/g, "<code>$1</code>");
    // 图片（须在链接之前）：URL 走 safeURL 白名单（原本 esc 后直接拼，引号+协议都没管）
    x = x.replace(/!\[([^\]]*)\]\(([^)]+)\)/g, function (m, alt, src) {
      const u = safeURL(src);
      return u ? '<img src="' + u + '" alt="' + alt + '" loading="lazy" style="max-width:100%">' : m;
    });
    // 链接
    x = x.replace(/\[([^\]]+)\]\(([^)]+)\)/g, function (m, text, href) {
      const u = safeURL(href);
      return u ? '<a href="' + u + '" target="_blank" rel="noopener">' + text + "</a>" : m;
    });
    x = x.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
    x = x.replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
    // 删除线
    x = x.replace(/~~([^~]+)~~/g, "<del>$1</del>");
    // 高亮 ==x==
    x = x.replace(/==([^=]+)==/g, "<mark>$1</mark>");
    x = x.replace(/\n/g, "<br>");
    return x;
  }
  // 列表解析：支持缩进嵌套与任务列表 - [ ] / - [x]
  function parseList(lines, start) {
    const first = lines[start].match(/^(\s*)([-*+]|\d+\.)\s+/);
    const baseIndent = first[1].length;
    const ordered = /\d+\./.test(first[2]);
    const tag = ordered ? "ol" : "ul";
    let html = "<" + tag + ">";
    let i = start;
    while (i < lines.length) {
      const m = lines[i].match(/^(\s*)([-*+]|\d+\.)\s+(.*)$/);
      if (!m) break;
      const indent = m[1].length;
      if (indent < baseIndent) break;
      if (indent > baseIndent) {
        const sub = parseList(lines, i);
        html = html.replace(/<\/li>$/, sub.html + "</li>");
        i = sub.next;
        continue;
      }
      let text = m[3];
      const task = text.match(/^\[([ xX])\]\s+(.*)$/);
      if (task) {
        const checked = task[1].toLowerCase() === "x";
        html += '<li class="task"><input type="checkbox" disabled' + (checked ? " checked" : "") +
          ">" + inline(task[2]) + "</li>";
      } else {
        html += "<li>" + inline(text) + "</li>";
      }
      i++;
    }
    return { html: html + "</" + tag + ">", next: i };
  }
  // 表格辅助：按未转义的 | 拆单元格
  function splitRow(line) {
    let s = String(line).trim();
    if (s.startsWith("|")) s = s.slice(1);
    if (s.endsWith("|")) s = s.slice(0, -1);
    const cells = [];
    let cur = "";
    for (let k = 0; k < s.length; k++) {
      if (s[k] === "\\" && s[k + 1] === "|") { cur += "|"; k++; }
      else if (s[k] === "|") { cells.push(cur.trim()); cur = ""; }
      else cur += s[k];
    }
    cells.push(cur.trim());
    return cells;
  }
  function isSepRow(line) {
    return /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(line);
  }
  function isTableStart(lines, i) {
    return i + 1 < lines.length && String(lines[i]).includes("|") && isSepRow(lines[i + 1]);
  }
  function alignOf(sep) {
    return splitRow(sep).map((c) => {
      const l = c.startsWith(":"), r = c.endsWith(":");
      if (l && r) return "center"; if (r) return "right"; if (l) return "left"; return "";
    });
  }
  // markdown：各级标题 / 代码块（带复制）/ 表格 / 列表 / 引用 / 行内
  function md(s) {
    const lines = String(s == null ? "" : s).split("\n");
    let html = "", i = 0;
    while (i < lines.length) {
      const line = lines[i];
      // 围栏代码块
      const fence = line.match(/^\s*```(\w*)\s*$/);
      if (fence) {
        const lang = fence[1] || "";
        const buf = [];
        i++;
        while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) { buf.push(lines[i]); i++; }
        i++; // 跳过结束围栏
        html += '<div class="code-wrap">' +
          (lang ? '<span class="code-lang">' + esc(lang) + "</span>" : "") +
          '<button class="code-copy" type="button">复制</button>' +
          "<pre><code>" + esc(buf.join("\n")) + "</code></pre></div>";
        continue;
      }
      // 表格（当前行含 | 且下一行是分隔行）
      if (isTableStart(lines, i)) {
        const header = splitRow(line);
        const aligns = alignOf(lines[i + 1]);
        i += 2;
        let th = "<tr>" + header.map((c, k) =>
          '<th' + (aligns[k] ? ' style="text-align:' + aligns[k] + '"' : "") + ">" + inline(c) + "</th>").join("") + "</tr>";
        let tb = "";
        while (i < lines.length && String(lines[i]).includes("|") && !/^\s*$/.test(lines[i])) {
          const cells = splitRow(lines[i]);
          tb += "<tr>" + cells.map((c, k) =>
            "<td" + (aligns[k] ? ' style="text-align:' + aligns[k] + '"' : "") + ">" + inline(c) + "</td>").join("") + "</tr>";
          i++;
        }
        html += '<div class="md-table-wrap"><table><thead>' + th + "</thead><tbody>" + tb + "</tbody></table></div>";
        continue;
      }
      // 标题
      const h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) { const n = h[1].length; html += "<h" + n + ">" + inline(h[2]) + "</h" + n + ">"; i++; continue; }
      // 分隔线
      if (/^\s*(-{3,}|\*{3,})\s*$/.test(line)) { html += "<hr>"; i++; continue; }
      // 引用
      if (/^\s*>\s?/.test(line)) {
        const buf = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) { buf.push(lines[i].replace(/^\s*>\s?/, "")); i++; }
        html += "<blockquote>" + inline(buf.join("\n")) + "</blockquote>";
        continue;
      }
      // 列表（有序/无序，支持缩进嵌套与任务列表）
      if (/^\s*([-*+]|\d+\.)\s+/.test(line)) {
        const consumed = parseList(lines, i);
        html += consumed.html;
        i = consumed.next;
        continue;
      }
      // 空行
      if (/^\s*$/.test(line)) { i++; continue; }
      // 段落
      const buf = [line]; i++;
      while (i < lines.length && !/^\s*$/.test(lines[i]) && !/^\s*```/.test(lines[i]) &&
        !/^#{1,6}\s/.test(lines[i]) && !/^\s*[-*+]\s+/.test(lines[i]) &&
        !/^\s*\d+\.\s+/.test(lines[i]) && !/^\s*>\s?/.test(lines[i]) &&
        !/^\s*(-{3,}|\*{3,})\s*$/.test(lines[i]) && !isTableStart(lines, i)) { buf.push(lines[i]); i++; }
      html += "<p>" + inline(buf.join("\n")) + "</p>";
    }
    return html;
  }

  // 服务端把 @file:<abs> 展开成了「读取图片 /path」「读取文件 /path」指令（模型要靠它去读附件）。
  // 这些指令对用户是噪音——附件已用缩略图展示，正文里把它们去掉。
  function stripAttachDirectives(text, atts) {
    if (!text || !atts || !atts.length) return text;
    const paths = atts.map((a) => a && a.path).filter(Boolean);
    if (!paths.length) return text;
    const drop = new Set();
    paths.forEach((p) => {
      drop.add("读取图片 " + p);
      drop.add("读取文件 " + p);
      drop.add("@file:" + p);
    });
    const kept = text.split("\n").filter((line) => !drop.has(line.trim()));
    return kept.join("\n").replace(/\n{3,}/g, "\n\n").trim();
  }

  // ==================== 轻提示 toast（命令式，不归 Vue 管） ====================
  let toastTimer = null;
  function showToast(text) {
    if (!text) return;
    let el = document.getElementById("toast-bar");
    if (!el) {
      el = document.createElement("div");
      el.id = "toast-bar";
      el.className = "toast-bar";
      document.body.appendChild(el);
    }
    el.textContent = text;
    void el.offsetWidth;   // 强制 reflow 让重复提示也能重新播放淡入动画
    el.classList.add("show");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.remove("show"), 4000);
  }

  // ==================== 图片放大预览 lightbox（命令式，不归 Vue 管） ====================
  // 全屏遮罩 + 可滚动缩放：滚轮/双指以指针位置为锚点缩放，按住拖动平移，
  // 双击在「适应窗口」与 2× 之间切换，点背景/X/Esc 关闭。
  let lightbox = null;
  let lbView = { scale: 1, x: 0, y: 0 };
  function lbApply() {
    if (!lightbox) return;
    const img = lightbox.querySelector(".lightbox-img");
    img.style.transform = "translate(" + lbView.x + "px," + lbView.y + "px) scale(" + lbView.scale + ")";
  }
  function lbReset() { lbView = { scale: 1, x: 0, y: 0 }; lbApply(); }
  // 以屏幕坐标 (cx,cy) 为锚点缩放 factor 倍：锚点下的像素保持不动。
  function lbZoomAt(cx, cy, factor) {
    if (!lightbox) return;
    const stage = lightbox.querySelector(".lightbox-stage");
    const s0 = lbView.scale;
    const s1 = Math.min(12, Math.max(0.2, s0 * factor));
    if (Math.abs(s1 - s0) < 1e-4) return;
    const r = stage.getBoundingClientRect();
    const px = cx - (r.left + r.width / 2) - lbView.x;
    const py = cy - (r.top + r.height / 2) - lbView.y;
    const k = s1 / s0;
    lbView.x -= px * (k - 1);
    lbView.y -= py * (k - 1);
    lbView.scale = s1;
    lbApply();
  }
  function ensureLightbox() {
    if (lightbox) return lightbox;
    lightbox = document.createElement("div");
    lightbox.className = "lightbox hidden";
    lightbox.innerHTML =
      '<div class="lightbox-stage"><img class="lightbox-img" alt="" draggable="false"></div>' +
      '<button class="lightbox-close" type="button" title="关闭">✕</button>' +
      '<div class="lightbox-cap"></div>' +
      '<div class="lightbox-tip">滚轮 / 双指缩放 · 拖动平移 · 双击还原 · Esc 关闭</div>';
    document.body.appendChild(lightbox);
    const stage = lightbox.querySelector(".lightbox-stage");
    const img = lightbox.querySelector(".lightbox-img");

    // 点遮罩空白处或 ✕ 关闭；点图片本身不关闭（方便拖动查看）。
    let press = null;
    stage.addEventListener("click", (e) => {
      if (!press) return;
      const moved = Math.hypot(e.clientX - press.x, e.clientY - press.y);
      if (press.target === stage && moved < 6) closeLightbox();
    });
    lightbox.querySelector(".lightbox-close").addEventListener("click", () => closeLightbox());

    stage.addEventListener("wheel", (e) => {
      e.preventDefault();
      lbZoomAt(e.clientX, e.clientY, e.deltaY < 0 ? 1.18 : 1 / 1.18);
    }, { passive: false });

    stage.addEventListener("dblclick", (e) => {
      e.preventDefault();
      if (lbView.scale > 1.01) lbReset();
      else { lbView = { scale: 1, x: 0, y: 0 }; lbZoomAt(e.clientX, e.clientY, 2); }
    });

    // 拖动平移 + 双指缩放（Pointer Events 统一鼠标/触摸/触控笔）
    const pointers = new Map();
    let lastPinch = 0;
    const pinchDist = () => {
      const v = Array.from(pointers.values());
      return Math.hypot(v[0].x - v[1].x, v[0].y - v[1].y);
    };
    const pinchMid = () => {
      const v = Array.from(pointers.values());
      return { x: (v[0].x + v[1].x) / 2, y: (v[0].y + v[1].y) / 2 };
    };
    stage.addEventListener("pointerdown", (e) => {
      press = { target: e.target, x: e.clientX, y: e.clientY };
      stage.setPointerCapture(e.pointerId);
      pointers.set(e.pointerId, {
        x: e.clientX, y: e.clientY, dx0: e.clientX, dy0: e.clientY, ox: lbView.x, oy: lbView.y,
      });
      if (pointers.size === 1) stage.classList.add("grabbing");
      lastPinch = pointers.size === 2 ? pinchDist() : 0;
    });
    stage.addEventListener("pointermove", (e) => {
      const p = pointers.get(e.pointerId);
      if (!p) return;
      p.x = e.clientX; p.y = e.clientY;
      if (pointers.size === 1) {
        lbView.x = p.ox + (p.x - p.dx0);
        lbView.y = p.oy + (p.y - p.dy0);
        lbApply();
      } else if (pointers.size === 2) {
        const d = pinchDist();
        if (lastPinch > 0 && d > 0) { const m = pinchMid(); lbZoomAt(m.x, m.y, d / lastPinch); }
        lastPinch = d;
      }
    });
    const lbEnd = (e) => {
      pointers.delete(e.pointerId);
      if (pointers.size < 2) lastPinch = 0;
      if (pointers.size === 0) stage.classList.remove("grabbing");
    };
    stage.addEventListener("pointerup", lbEnd);
    stage.addEventListener("pointercancel", lbEnd);
    lightbox.addEventListener("keydown", (e) => { if (e.key === "Escape") closeLightbox(); });
    return lightbox;
  }
  function openLightbox(src, name) {
    const lb = ensureLightbox();
    const img = lb.querySelector(".lightbox-img");
    img.classList.add("loading");
    img.addEventListener("load", () => img.classList.remove("loading"), { once: true });
    img.src = src;
    lb.querySelector(".lightbox-cap").textContent = name || "";
    lbReset();
    lb.classList.remove("hidden");
    document.body.classList.add("lb-open");
    lb.tabIndex = 0;
    lb.focus();
  }
  function closeLightbox() {
    if (!lightbox) return;
    lightbox.classList.add("hidden");
    lightbox.querySelector(".lightbox-img").removeAttribute("src");
    lbReset();
    document.body.classList.remove("lb-open");
  }
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && lightbox && !lightbox.classList.contains("hidden")) closeLightbox();
  });

  // 复制（带降级）
  async function copyPlain(txt) {
    try { await navigator.clipboard.writeText(txt); }
    catch (e) {
      const ta = document.createElement("textarea");
      ta.value = txt; ta.style.position = "fixed"; ta.style.opacity = "0";
      document.body.appendChild(ta); ta.select();
      try { document.execCommand("copy"); } catch (e2) {}
      document.body.removeChild(ta);
    }
  }

  // ==================== 应用 ====================
  const app = createApp({
    setup() {
      // ---------- 模板用 DOM 引用 ----------
      const logEl = ref(null);
      const procBodyEl = ref(null);
      const inputEl = ref(null);
      const fileInputEl = ref(null);
      const wsFileInputEl = ref(null);

      // ---------- 响应式状态（模板直接读） ----------
      const S = reactive({
        // 鉴权 / 登录
        authed: false, version: "",
        loginUser: "", loginPass: "", loginErr: "", loginBusy: false,
        modelTag: "", mode: "chat",
        // 会话与对话流
        convs: [], curConv: null, turns: [],
        histHasMore: false, histBusy: false, stickBottom: true,
        // 过程面板
        procCollapsed: lsGet("mizar-proc-collapsed") === "1",
        stepsAutoScroll: lsGet("mizar-steps-autoscroll") !== "0",
        // 侧栏
        pinned: lsGet("mizar-pin") === "1", sideCollapsed: false,
        // 输入区
        inputText: "", composerCompact: false, interruptMode: lsGet("mizar-queue-mode") !== "1",
        quickMsg: "", attachList: [], dragOver: false, uploading: false,
        queue: [], statusSegs: [], theme: "light",
        // 工作空间面板
        wsOpen: false, wsRoot: "", wsFiles: [], wsEmptyText: "", wsUploadMsg: "",
        wsProgress: null, wsDragOver: false,
        // 设置面板
        settingsOpen: false, settingsMsg: "",
        providerList: [], providerSel: "", providerCurrent: "", providerHint: "",
        pvName: "", pvURL: "", pvKey: "", pvModel: "",
        setModel: "", setThinking: "auto", setTitleModel: "", setMaxHistory: 50, setCacheMiss: "",
        setTemp: 0.7, setTopp: 1, tempTouched: false, toppTouched: false,
        setMaxTokens: "", setWorkspaceRoot: "", setSystem: "",
        modelList: [], modelHint: "",
        wsRootHint: "", wsUsageLine: "", cleanDays: 30, cleanCandidates: [], cleanHint: "",
        qkModel: "", qkThinking: "auto",
        // 资产面板（技能 / 插件 / A2A / 技能市场）——2026-12-30 补齐，此前这些能力在 WebUI 零界面
        assetsOpen: false, assetsTab: "skills", assetMsg: "",
        skillQ: "", skills: [],
        cmdList: [],
        plugins: [],
        a2a: { available: false },
        marketQ: "", marketRows: [],
        // ask_user_question 弹窗
        ask: null,
      });

      // ---------- 非响应式运行时状态 ----------
      let ws = null;
      let historyList = [];   // 输入历史
      let historyIndex = 0;
      let historySaved = "";
      let historyState = Object.create(null);
      let renderedStamp = Object.create(null);
      let busyConv = null;
      const busyConvs = reactive(new Set());
      const runningConvs = reactive(new Set());
      const runningConv = ref(null);
      let evtLog = {};
      let noticeSeen = {};
      let turnSeq = 0;
      let liveTurn = null;    // 当前正在跑的那一轮（turn 对象）
      let liveReply = null;   // 当前正在流式写的答复 item
      let thinkStep = null;   // 当前思考步骤（steps 里的 reactve 项）
      let streamBuf = "";
      let streamStep = -1;
      let queueSeq = 0;
      let pruned = false;
      const QUEUE_TTL_MS = 24 * 3600 * 1000;
      let statusTimer = null;
      let wsReconnectDelay = 500;
      let wsReconnectTimer = null;
      let wsEverOpened = false;
      let pendingBackfill = false;
      let evtCursor = {};
      let wsFrameConv = null;
      let hbTimer = null;
      let hbLastPong = 0;
      let backfilling = false;
      let syncing = false;
      let lastResumeAt = 0;
      let histLoading = false;
      let panelUserUp = false;
      let panelLastAutoTop = -1;
      let sidebarToggled = false;
      let curSettings = {};
      let cleanDaysUsed = 0;
      let draining = false;
      let baseTitle = "开阳 Mizar";
      let quickTimer = null;
      let draftSaveTimer = null;
      let toastTimer = null;
      const STICK_THRESHOLD = 48;
      const STREAM_RENDER_MS = 50;
      let streamRenderPending = false;
      let streamRenderTimer = null;
      let lastStreamRenderAt = 0;

      // ---------- 计算属性 ----------
      const inputPlaceholder = computed(() => S.mode === "chat"
        ? "普通对话：直接问答，Enter 发送 / Shift+Enter 换行"
        : "Agent 模式：可调用工具执行任务，Enter 发送 / Shift+Enter 换行");
      const procRounds = computed(() => S.turns.filter((t) => t.steps.length > 0));
      const procInfo = computed(() => {
        let n = 0;
        for (const t of S.turns) n += t.steps.length;
        return n ? (n + " 步") : "";
      });
      const queueMine = computed(() => S.queue.filter((x) => x.conv === S.curConv));
      const queueHead = computed(() => {
        const mine = queueMine.value;
        const nSteer = mine.filter((x) => x.kind === "steer").length;
        const nPending = mine.filter((x) => x.kind === "steer-pending").length;
        const nQueue = mine.length - nSteer - nPending;
        const head = [];
        if (nSteer) head.push(nSteer + " 条已注入当前任务");
        if (nPending) head.push(nPending + " 条注入中…");
        if (nQueue) head.push(nQueue + " 条等待发送");
        return head.join(" · ");
      });
      // cmdCands 输入框以 `/` 开头且还没敲空格时的命令候选（Tab 补全第一个）。
      const cmdCands = computed(() => {
        const t = (S.inputText || "").trim();
        if (!t.startsWith("/") || t.indexOf(" ") >= 0 || t.indexOf("\n") >= 0) return [];
        const q = t.slice(1).toLowerCase();
        const out = [];
        for (const c of S.cmdList) {
          const n = (c.name || "").toLowerCase();
          if (!q || n.startsWith(q) || n.indexOf(q) >= 0) out.push(c);
        }
        return out.slice(0, 8);
      });
      function pickCommand(c) {
        S.inputText = "/" + c.name + " ";
        nextTick(() => { if (inputEl.value) { inputEl.value.focus(); autoGrow(); } });
      }
      async function loadCommands() {
        try { const j = await api("/web/api/commands"); S.cmdList = j.commands || []; } catch (e) {}
      }
      const abortVisible = computed(() => isConvRunningHere(S.curConv));
      const askTitle = computed(() => !S.ask ? "" :
        (S.ask.questions.length > 1 ? ("需要你的选择（" + S.ask.questions.length + " 个问题）") : "需要你的选择"));

      // ---------- 小工具 ----------
      function flashQuick(msg) {
        S.quickMsg = msg;
        if (quickTimer) clearTimeout(quickTimer);
        quickTimer = setTimeout(() => { S.quickMsg = ""; }, 1500);
        // compact 态（移动端默认）下 #quickMsg 所在的 .quickbar 是 display:none，
        // 于是「已排队 / 上传失败 / 停止失败」这类反馈全看不见 —— 补一条 toast 兜底。
        if (S.composerCompact && msg) showToast(msg);
      }
      function setModelTag(m) { S.modelTag = m || ""; }
      // refreshRuntimeState 重拉服务端运行时状态（模型/思考等级/设置项）。
      // 斜杠命令（/model /think /provider /config …）改的是服务端，前端不重拉的话
      // 头部模型标签、快捷参数行、设置面板全是旧值（2026-12-30 审计）。
      async function refreshRuntimeState() {
        try {
          const j = await api("/web/api/settings");
          if (j && j.model) setModelTag(j.model);
          if (j && j.settings) loadSettings(j.settings);
        } catch (e) { /* 拉不到就保持原样，不打扰用户 */ }
      }
      function applyBrowserTitle() {
        const c = S.convs.find((x) => x.id === S.curConv);
        const t = c && c.title && c.title !== "新会话" ? c.title : "";
        document.title = t ? (t + " · " + baseTitle) : baseTitle;
      }
      function applyVersion(v) {
        if (!v) return;
        S.version = v;
        baseTitle = "开阳 Mizar " + v;
        applyBrowserTitle();
      }
      function syncHistHint() {
        const st = historyState[S.curConv];
        S.histHasMore = !!(st && st.hasMore);
        S.histBusy = !!(st && st.busy);
      }
      function isConvRunningHere(convId) {
        if (busyConvs.has(convId)) return true;
        if (runningConvs.size > 0) return runningConvs.has(convId);
        return (runningConv.value !== null && runningConv.value === convId);
      }
      function setConvs(list) {
        S.convs = (list || []).slice().sort((a, b) => new Date(b.updated_at || 0) - new Date(a.updated_at || 0));
      }

      // ---------- 主题 ----------
      function applyTheme(t) {
        document.documentElement.setAttribute("data-theme", t);
        lsSet("mizar-theme", t);
        S.theme = t;
      }
      function toggleTheme() {
        applyTheme(S.theme === "dark" ? "light" : "dark");
      }
      (function initTheme() {
        let t = "light";
        try {
          t = localStorage.getItem("mizar-theme") ||
            (window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
        } catch (e) {}
        applyTheme(t);
      })();

      // ---------- 侧栏常驻锁定 / 抽屉 ----------
      function applyPin() {
        lsSet("mizar-pin", S.pinned ? "1" : "0");
        if (S.pinned) S.sideCollapsed = false;
      }
      function togglePin() { S.pinned = !S.pinned; applyPin(); }
      function toggleSidebar() {
        if (S.pinned && !isMobile()) return;
        const willOpen = S.sideCollapsed;
        S.sideCollapsed = !S.sideCollapsed;
        sidebarToggled = willOpen;
      }
      function closeSidebar() { S.sideCollapsed = true; sidebarToggled = false; }
      function collapseOnMobile() {
        if (isMobile()) { S.sideCollapsed = true; return; }
        if (S.pinned) return;
      }
      document.addEventListener("click", (e) => {
        if (S.pinned && !isMobile()) return;
        if (!sidebarToggled) return;
        const sb = document.getElementById("sidebar");
        const mb = document.getElementById("menuBtn");
        if ((sb && sb.contains(e.target)) || (mb && mb.contains(e.target))) return;
        S.sideCollapsed = true;
        sidebarToggled = false;
      });
      let wasMobile = isMobile();
      window.addEventListener("resize", () => {
        const nowMobile = isMobile();
        if (wasMobile && !nowMobile) S.sideCollapsed = false;
        wasMobile = nowMobile;
        autoGrow();
      });

      // ---------- API ----------
      async function api(path, opts) {
        const r = await fetch(path, Object.assign({ credentials: "same-origin" }, opts || {}));
        let j = null;
        try { j = await r.json(); } catch (e) {}
        if (r.status === 401) { showLogin(); throw new Error("未登录"); }
        if (!r.ok) {
          const err = new Error((j && j.error && j.error.message) || ("HTTP " + r.status));
          err.status = r.status;
          throw err;
        }
        return j;
      }

      // ---------- 会话消息数据结构（turn / item） ----------
      function mkAtts(attachments, conv) {
        if (!attachments || !attachments.length) return [];
        return attachments.map((a) => {
          const nm = (a && a.name) || "";
          return { name: nm, isImg: isImageName(nm), src: attachURL(conv, nm) };
        });
      }
      function mkUserItem(text, ts, attachments, opts) {
        const steer = !!(opts && opts.steer);
        const conv = (opts && opts.conv) || S.curConv;
        const src = text == null ? "" : String(text);
        return reactive({
          t: "user",
          steer: steer,
          raw: stripAttachDirectives(src, attachments),
          tsText: fmtTs(ts),
          atts: mkAtts(attachments, conv),
        });
      }
      // 答复 item：text 原文 / html 渲染结果（预计算，渲染路径里不再调 md）
      function mkReplyItem(text, ts, kind, who) {
        const k = kind || "assistant";
        const s = text == null ? "" : String(text);
        return reactive({
          t: "reply", kind: k, who: who || (k === "sys" ? "系统" : "开阳"),
          text: s, html: k === "sys" ? "" : md(s), raw: s,
          tsText: fmtTs(ts), streaming: false, stopped: false,
        });
      }
      function mkTurn() {
        return reactive({ id: ++turnSeq, items: [], steps: [], procTitle: "过程", procOpen: false });
      }
      function newTurn() {
        resetTurn();
        const t = mkTurn();
        S.turns.push(t);
        liveTurn = t;
        return t;
      }
      function ensureLiveTurn() { return liveTurn || newTurn(); }
      // 把一批历史消息渲染成轮（turn）
      function turnsFromMessages(msgs, opts) {
        const out = [];
        let cur = null;
        const ensure = () => { if (!cur) { cur = mkTurn(); out.push(cur); } return cur; };
        (msgs || []).forEach((m) => {
          if (m.role === "user") {
            cur = mkTurn(); out.push(cur);
            cur.items.push(mkUserItem(m.content, m.ts, m.attachments));
            cur.procTitle = compact(m.content || "", 24) || "过程";
          } else if (m.role === "system") {
            ensure().items.push({ t: "sys", text: m.content });
          } else if (m.role === "assistant" && m.kind === "tool") {
            appendToolStep(ensure(), m);
          } else if (m.role === "assistant") {
            ensure().items.push(mkReplyItem(m.content, m.ts, "assistant"));
          } else {
            ensure().steps.push({ k: "text", text: compact(m.content, 300) });
          }
        });
        // 非 prepend（当前这批就是全部历史）时，最新一轮的过程分组默认展开
        if (!(opts && opts.prepend) && out.length) out[out.length - 1].procOpen = true;
        return out;
      }
      // 历史回放用的工具过程：模型说明 + 参数 + 结果
      function appendToolStep(t, m) {
        if (m.reason) t.steps.push({ k: "text", text: compact(m.reason, 300) });
        t.steps.push({ k: "tool", tool: m.tool || "", args: compact(m.args, 160), err: !!m.err });
        const body = m.err || m.result;
        if (body) t.steps.push({ k: "res", text: compact(body, 200) });
      }
      function addErrorBubble(text) {
        const t = ensureLiveTurn();
        t.items.push(mkReplyItem(text, undefined, "error", "错误"));
      }
      function addSysBubble(text) {
        const t = ensureLiveTurn();
        t.items.push({ t: "sys", text: text });
        scrollLog();
      }
      function addUserMsg(text, ts, attachments) {
        const t = ensureLiveTurn();
        t.items.push(mkUserItem(text, ts, attachments));
        t.procTitle = compact(text == null ? "" : String(text), 24) || "过程";
        scrollLog();
      }
      // 打断/注入成功的消息：已经进入当前循环，直接在本轮里显示成一条「我」的插话。
      function addSteerMsg(conv, text, attachments) {
        if (conv && S.curConv && conv !== S.curConv) return;
        const t = ensureLiveTurn();
        t.items.push(mkUserItem(text, undefined, attachments, { steer: true, conv: conv || S.curConv }));
        scrollLog();
      }
      // 插话成功后「封口」当前回复气泡：之后的流式增量会 ensureReply() 新建一条
      // 回复项，显示在插话气泡的下一行——而不是继续塞进插话上方那条旧气泡里
      // （用户反馈：纠正发出去后，AI 响应纠正的文本没立马出现在纠正下面）。
      function sealLiveReply() {
        cancelStreamRender();
        if (liveReply) liveReply.streaming = false;
        liveReply = null;
        streamBuf = "";
        streamStep = -1;
      }
      function replyHtml(it) {
        let h = it.html || "";
        if (it.stopped) h += '\n\n<span class="stopped">⏹ 任务已停止</span>';
        return h;
      }
      function clearLog() {
        cancelStreamRender();
        resetTurn();
        S.turns = [];
        syncHistHint();
      }
      function resetTurn() {
        cancelStreamRender();
        liveTurn = null; liveReply = null; thinkStep = null;
        streamBuf = ""; streamStep = -1;
      }

      // ---------- 过程面板 ----------
      function openProcRound(t) {
        for (const x of S.turns) if (x !== t && x.procOpen) x.procOpen = false;
        t.procOpen = true;
      }
      function toggleProcPanel() {
        S.procCollapsed = !S.procCollapsed;
        lsSet("mizar-proc-collapsed", S.procCollapsed ? "1" : "0");
        if (!S.procCollapsed) { panelUserUp = false; scrollStepsToEnd(); }
      }
      function onProcScroll() {
        const c = procBodyEl.value;
        if (!c) return;
        const atEnd = (c.scrollHeight - c.scrollTop - c.clientHeight) <= 24;
        if (atEnd) { panelUserUp = false; panelLastAutoTop = c.scrollTop; return; }
        if (panelLastAutoTop >= 0 && Math.abs(c.scrollTop - panelLastAutoTop) <= 2) return;
        panelUserUp = true;
      }
      // 新步骤进来时把面板滚到底（用户上翻过则不拽走；关掉自动滚动则完全不动）
      function scrollStepsToEnd() {
        if (!S.stepsAutoScroll) return;
        if (S.procCollapsed) return;
        nextTick(() => {
          if (panelUserUp) return;
          const c = procBodyEl.value;
          if (!c) return;
          c.scrollTop = c.scrollHeight;
          panelLastAutoTop = c.scrollTop;
        });
      }
      function onStepsAutoScrollChange() {
        lsSet("mizar-steps-autoscroll", S.stepsAutoScroll ? "1" : "0");
        if (S.stepsAutoScroll) {
          const c = procBodyEl.value;
          if (c) c.scrollTop = c.scrollHeight;
        }
      }

      // ---------- 滚动跟随（用户上翻后放弃自动滚底，贴底时恢复） ----------
      function onLogScroll() {
        const el = logEl.value;
        if (!el) return;
        S.stickBottom = (el.scrollHeight - el.scrollTop - el.clientHeight) <= STICK_THRESHOLD;
        const st = historyState[S.curConv];
        if (st && st.hasMore && !st.busy && el.scrollTop <= 8) loadOlderHistory();
      }
      function scrollLog() {
        if (!S.stickBottom) return;
        nextTick(() => { const el = logEl.value; if (el) el.scrollTop = el.scrollHeight; });
      }
      function scrollLogForce() {
        S.stickBottom = true;
        nextTick(() => { const el = logEl.value; if (el) el.scrollTop = el.scrollHeight; });
      }
      function finalizeTurn() {
        if (liveReply) liveReply.streaming = false;
        if (thinkStep) { thinkStep.cursor = false; thinkStep = null; }
        scrollLog();
      }

      // ---------- 复制 ----------
      async function copyMsg(txt, ev) {
        await copyPlain(txt == null ? "" : String(txt));
        const btn = ev && ev.currentTarget;
        if (btn) {
          const old = btn.textContent;
          btn.textContent = "已复制";
          setTimeout(() => { btn.textContent = old; }, 900);
        }
      }
      // 事件委托：代码块复制按钮在 v-html 里，只能用委托
      function onLogClick(e) {
        const cc = e.target.closest && e.target.closest(".code-copy");
        if (cc) {
          const code = cc.parentElement.querySelector("pre code");
          if (code) copyPlain(code.textContent).then(() => {
            const old = cc.textContent;
            cc.textContent = "已复制";
            setTimeout(() => { cc.textContent = old; }, 900);
          });
          return;
        }
      }
      function copyVersion() {
        const txt = (S.version || "").trim();
        if (!txt || txt === "v—") return;
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(txt).then(
            () => flashQuick("已复制版本号：" + txt),
            () => flashQuick("复制失败：" + txt)
          );
        } else flashQuick("版本号：" + txt);
      }

      // ---------- 登录 ----------
      async function checkAuth() {
        try { enterApp(await api("/web/api/me")); }
        catch (e) { if (e.message !== "未登录") showLogin(); }
      }
      function showLogin() {
        S.authed = false;
        if (ws) { try { ws.close(); } catch (e) {} ws = null; }
        // 登出后必须停掉状态轮询：此前它继续每 3s 打一次 401（2026-12-30 审计）
        stopStatusPoll();
      }
      function enterApp(j) {
        S.authed = true;
        setModelTag(j.model);
        applyVersion(j.version);
        nextTick(() => { if (inputEl.value) inputEl.value.focus(); });
        connectWS();
        loadQueue();
        startStatusPoll();
        loadSettings(j.settings);
        loadCommands();
        loadConversations(true);
        if (isMobile()) S.sideCollapsed = true;
      }
      async function doLogin() {
        S.loginErr = "";
        S.loginBusy = true;
        try {
          const uname = (S.loginUser || "").trim() || "admin";
          await api("/web/api/login", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ username: uname, password: S.loginPass }),
          });
          S.loginPass = "";
          enterApp(await api("/web/api/me"));
        } catch (err) {
          S.loginErr = err.message || "登录失败";
        } finally { S.loginBusy = false; }
      }
      async function doLogout() {
        await fetch("/web/api/logout", { method: "POST", credentials: "same-origin" }).catch(() => {});
        showLogin();
      }

      // ---------- 模式切换 ----------
      function setMode(m) { S.mode = m; }

      // ---------- 会话管理 ----------
      async function loadConversations(autoSelect) {
        try { const j = await api("/web/api/conversations"); setConvs(j.conversations || []); }
        catch (e) { S.convs = []; }
        pruneStaleQueue();
        if (autoSelect) {
          let last = null;
          try { last = localStorage.getItem("mizar-last-conv"); } catch (e) {}
          const pick = last && S.convs.some((c) => c.id === last) ? last : (S.convs.length ? S.convs[0].id : null);
          if (pick) selectConv(pick);
          else createConv();
        }
      }
      async function selectConv(id) {
        if (!id) return;
        S.curConv = id;
        wsFrameConv = id;
        lsSet("mizar-last-conv", id);
        collapseOnMobile();
        clearLog();
        if (S.ask) closeAsk();
        restorePendingAsks();
        try {
          const j = await api("/web/api/conversation?id=" + encodeURIComponent(id) + "&limit=50");
          const c = j.conversation;
          // 期间用户又切到了别的会话：这批历史已不属于当前 DOM，直接丢弃
          if (S.curConv !== id) return;
          renderedStamp[id] = c.updated_at || "";
          // 历史分页状态：默认只拉最近 50 条，向上滚动再按需加载更早批次。
          historyState[id] = {
            before: j.next_before != null ? j.next_before : (j.total || (c.messages || []).length),
            total: j.total || (c.messages || []).length,
            hasMore: !!j.has_more,
            busy: false,
          };
          const msgs = c.messages || [];
          // 历史里渲染过的 notice 按 seq 记入 noticeSeen，避免重连 backfill 时重放两遍
          for (const mm of msgs) if (mm.role === "system" && typeof mm.seq === "number") {
            if (!noticeSeen[id]) noticeSeen[id] = new Set();
            noticeSeen[id].add(mm.seq);
          }
          S.turns = turnsFromMessages(msgs);
          syncHistHint();
          await nextTick();
          scrollLogForce();   // 切会话总是从最新处开始看
          setMode(c.mode === "agent" ? "agent" : "chat");
          const liveHere = isConvRunningHere(id);
          if (liveHere) {
            newTurn();
            replayEvtLog(id);
            backfillEvents(id, true).then(() => restoreDraft(id));
          } else {
            resumeConvIfRunning(id);
          }
          restoreInputDraft();
          if (S.wsOpen) wsRefresh();
          drainPending();
        } catch (e) { addErrorBubble(e.message); }
      }
      async function createConv() {
        try {
          const j = await api("/web/api/conversations", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ mode: S.mode }),
          });
          S.curConv = j.conversation.id;
          wsFrameConv = S.curConv;
          renderedStamp[S.curConv] = j.conversation.updated_at || "";
          await loadConversations(false);
          clearLog();
          collapseOnMobile();
          nextTick(() => { if (inputEl.value) inputEl.value.focus(); });
        } catch (e) { addErrorBubble(e.message); }
      }
      async function delConv(c) {
        if (!confirm("删除该会话？")) return;
        // 删除失败以前被静默吞掉：列表里会话还在，用户不知道发生了什么、只会反复点
        try {
          await api("/web/api/conversations?id=" + encodeURIComponent(c.id), { method: "DELETE" });
        } catch (e) {
          flashQuick("删除失败：" + e.message);
          return;
        }
        if (c.id === S.curConv) { S.curConv = null; S.wsOpen = false; }
        await loadConversations(!S.curConv);
      }
      // renameConv 重命名会话（后端 PATCH 早已支持并置 title_manual，前端此前没入口）。
      async function renameConv(c) {
        const cur = (c && c.title) || "";
        const title = prompt("会话名称（留空取消）", cur === "新会话" ? "" : cur);
        if (title == null) return;
        const t = title.trim();
        if (!t || t === cur) return;
        try {
          await api("/web/api/conversation?id=" + encodeURIComponent(c.id), {
            method: "PATCH", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ title: t }),
          });
          await loadConversations(false);
          applyBrowserTitle();
        } catch (e) { flashQuick("重命名失败：" + e.message); }
      }
      // replayEvtLog 把某会话缓存的运行中事件重新渲染到当前 DOM（切回时补齐）。
      function replayEvtLog(convId) {
        const arr = evtLog[convId];
        if (!arr || !arr.length) return;
        const cur = convId;
        arr.forEach((e) => {
          if (S.curConv !== cur) return;
          if (e.kind === "tool_call") onToolCall(e.tool, e.args);
          else if (e.kind === "tool_result") onToolResult(e.tool, e.result);
          else if (e.kind === "stream") handleStream(e.step, e.delta, e.skind);
        });
        scrollLog();
      }

      // ---------- 历史分页 ----------
      async function loadOlderHistory() {
        if (!S.curConv || histLoading) return;
        const st = historyState[S.curConv];
        if (!st || !st.hasMore || st.busy) return;
        st.busy = true; histLoading = true; syncHistHint();
        const id = S.curConv;
        try {
          const j = await api("/web/api/conversation?id=" + encodeURIComponent(id) +
            "&limit=50&before=" + st.before);
          if (S.curConv !== id) return;
          const c = j.conversation;
          const msgs = c.messages || [];
          if (!msgs.length) { st.hasMore = false; return; }
          const el = logEl.value;
          const prevHeight = el ? el.scrollHeight : 0;
          const prevTop = el ? el.scrollTop : 0;
          const panel = procBodyEl.value;
          const panelDistBottom = panel ? (panel.scrollHeight - panel.scrollTop) : 0;
          for (const mm of msgs) if (mm.role === "system" && typeof mm.seq === "number") {
            if (!noticeSeen[id]) noticeSeen[id] = new Set();
            noticeSeen[id].add(mm.seq);
          }
          S.turns = turnsFromMessages(msgs, { prepend: true }).concat(S.turns);
          await nextTick();
          // 保持用户当前阅读位置：新内容插到顶部后，scrollTop 补偿新增的高度。
          if (el) el.scrollTop = prevTop + (el.scrollHeight - prevHeight);
          if (panel) panel.scrollTop = panelDistBottom ? (panel.scrollHeight - panelDistBottom) : 0;
          st.before = j.next_before != null ? j.next_before : st.before;
          st.hasMore = !!j.has_more;
          st.total = j.total || st.total;
        } catch (e) {
          console.warn("加载更早历史失败", e);
        } finally {
          st.busy = false; histLoading = false;
          syncHistHint();
        }
      }

      // ---------- 状态栏（对齐 TUI 状态栏） ----------
      function stopStatusPoll() {
        if (statusTimer) { clearTimeout(statusTimer); statusTimer = null; }
      }
      function startStatusPoll() {
        if (statusTimer) return;
        const tick = async () => {
          // 页面在后台就别轮询了：/web/api/status 每轮都会估算 tokens + fork git，
          // 多标签页/后台标签页白烧 CPU（2026-12-30 审计）。切回前台由 visibilitychange
          // 里的 resumeFromBackground 兜底。
          if (typeof document !== "undefined" && document.hidden) {
            statusTimer = setTimeout(tick, 3000);
            return;
          }
          try {
            const q = S.curConv ? ("?id=" + encodeURIComponent(S.curConv)) : "";
            const j = await api("/web/api/status" + q);
            const at = S.curConv;
            // 状态栏按「查询时所在会话」渲染：期间切走了就别把旧会话的上下文%画进新会话
            if (at !== S.curConv) { statusTimer = setTimeout(tick, 700); return; }
            renderStatus(j);
            const rc = (j && j.running) ? (j.running_conv || "") : null;
            const convList = (j && Array.isArray(j.running_convs)) ? j.running_convs : null;
            if (convList) {
              const next = new Set(convList);
              runningConvs.forEach((id) => { if (!next.has(id)) evtLog[id] = []; });
              runningConvs.clear();
              next.forEach((x) => runningConvs.add(x));
            } else if (rc !== runningConv.value) {
              if (runningConv.value && runningConv.value !== rc) evtLog[runningConv.value] = [];
              runningConvs.clear();
              if (rc) runningConvs.add(rc);
            }
            if (rc !== runningConv.value) runningConv.value = rc;
            // 本会话不在运行集合里就尝试补发排队消息（别的会话在跑不再阻挡）
            if (j && !runningConvs.has(S.curConv)) drainPending();
            statusTimer = setTimeout(tick, j && j.running ? 700 : 1500);
          } catch (e) {
            statusTimer = setTimeout(tick, 3000);
          }
        };
        tick();
      }
      function renderStatus(j) {
        const seg = [];
        // 项目行（对齐 TUI）：📁 目录 ⎇ 分支 ✱改动 │ MCP 已连/配置
        const pj = j.project || {};
        if (pj.dir || pj.dir_full) {
          let proj = '<span class="v teal">📁 ' + esc(pj.dir || pj.dir_full) + '</span>';
          if (pj.dir) proj += '<span class="k" title="' + esc(pj.dir_full || "") + '"></span>';
          if (pj.is_git && pj.branch) {
            proj += '<span class="k"> ⎇ </span><span class="v">' + esc(pj.branch) + '</span>';
            if (pj.dirty > 0) proj += '<span class="v yellow"> ✱' + pj.dirty + '</span>';
          }
          const mc = (pj.mcp_conf || 0) > 0 ? ('MCP ' + (pj.mcp_conn || 0) + '/' + pj.mcp_conf) : 'MCP -';
          proj += '<span class="k"> │ </span><span class="v">' + mc + '</span>';
          seg.push(proj);
        }
        // 插件状态段（status_bar 宿主函数写入，如 A2A "peer 3 msg 2"）：
        // 机器级事实，与 TUI 第一行同源（internal/uistatus）。
        const si = Array.isArray(j.status_items) ? j.status_items : [];
        if (si.length) {
          seg.push(si.map((it) => '<span class="v yellow">' + esc(it.text || "") + '</span>').join('<span class="k"> | </span>'));
        }
        const t = j.tokens || {};
        seg.push('<span class="k">tokens: </span><span class="v">' + fmtTok(t.total) +
          '</span><span class="k">(in:' + fmtTok(t.in) + ' out:' + fmtTok(t.out) + ')</span>');
        const ctx = j.context || {};
        if (ctx.limit > 0) {
          const pct = ctx.pct || 0;
          const cls = pct > 80 ? "red" : pct > 60 ? "yellow" : "green";
          // 悬停明细：估算 / 上限 / 窗口 / 窗口来源。窗口被供应商条目的旧值压住时
          // （2026-12-31：明明设了 1M 却在 11 万就压缩），来源一眼可见。
          let ctxTitle = '估算 ' + (ctx.est || 0) + ' / 上限 ' + ctx.limit + ' tokens';
          if (ctx.window) ctxTitle += '（窗口 ' + ctx.window;
          if (ctx.window_source) ctxTitle += '，来源：' + ctx.window_source;
          if (ctx.window) ctxTitle += '）';
          let ctxSeg = '<span class="k">上下文: </span><span class="v ' + cls + '" title="' + esc(ctxTitle) + '">' + pct.toFixed(0) + '%</span>';
          if (pct >= 100) {
            ctxSeg += '<span class="v red" title="自动压缩未生效时可手动执行 /compact"> ⚠可/compact</span>';
          }
          seg.push(ctxSeg);
        }
        const cacheTxt = t.have_cache ? ((t.cache_hit || 0).toFixed(0) + "%") : "-";
        seg.push('<span class="k">缓存: </span><span class="v">' + cacheTxt + '</span>');
        const sp = j.speed || 0;
        seg.push('<span class="v ' + (sp > 0 ? "yellow" : "") + '">' + (sp > 0 ? sp.toFixed(0) + " tok/s" : ". tok/s") + '</span>');
        seg.push('<span class="v teal">' + esc(j.model || "") + '</span>');
        seg.push('<span class="k">思考: </span><span class="v">' + esc(j.thinking || "auto") + '</span>');
        S.statusSegs = seg;
      }

      // ---------- WebSocket 事件 ----------
      let wsReconnectDelayLocal = wsReconnectDelay;
      function setCursor(conv, seq) {
        if (typeof seq !== "number" || seq <= 0) return;
        const k = conv == null ? "" : conv;
        if (!evtCursor[k] || seq > evtCursor[k]) evtCursor[k] = seq;
      }
      function getCursor(conv) { return evtCursor[conv == null ? "" : conv] || 0; }
      // 一次性 WS 帧（hello / pong）带「触发时所在会话」快照，回调前核对 curConv 未变
      function wsFrameMatches(c) { return wsFrameConv === c && S.curConv === c; }
      function connectWS() {
        if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return;
        const proto = location.protocol === "https:" ? "wss" : "ws";
        const sock = new WebSocket(proto + "://" + location.host + "/web/ws");
        ws = sock;
        sock.onopen = () => {
          wsReconnectDelayLocal = 500;
          wsEverOpened = true;
          const opened = S.curConv;
          startHeartbeat(sock);
          restorePendingAsks();
          if (wsFrameMatches(opened)) {
            backfillEvents(opened, true);
            refreshAfterReconnect();
          }
        };
        sock.onmessage = (ev) => {
          let m;
          try { m = JSON.parse(ev.data); } catch (e) { return; }
          if (m.type === "pong") { hbLastPong = Date.now(); return; }
          if (m.type === "hello") {
            const at = S.curConv;
            reconcileBusy();
            if (wsFrameMatches(at) && m.running && m.running_conv === at) backfillEvents(at, true);
            return;
          }
          if (m.type !== "event") return;
          handleServerEvent(m);
          // seq 缺口检测：链路抖动丢了一条时（极少数），补偿性补齐。
          if (typeof m.seq === "number") {
            const conv = m.conversation_id == null ? "" : m.conversation_id;
            const prev = getCursor(conv);
            if (prev && m.seq > prev + 1 && conv === S.curConv) backfillEvents(conv, false);
          }
        };
        sock.onerror = () => { /* onclose 会接手 */ };
        sock.onclose = () => {
          if (ws !== sock) return;
          ws = null;
          stopHeartbeat();
          scheduleReconnect();
        };
      }
      function startHeartbeat(sock) {
        stopHeartbeat();
        hbLastPong = Date.now();
        hbTimer = setInterval(() => {
          if (ws !== sock || sock.readyState !== WebSocket.OPEN) return;
          if (Date.now() - hbLastPong > 55000) { try { sock.close(); } catch (e) {} return; }
          try { sock.send(JSON.stringify({ type: "ping" })); } catch (e) {}
        }, 25000);
      }
      function stopHeartbeat() { if (hbTimer) { clearInterval(hbTimer); hbTimer = null; } }
      function scheduleReconnect() {
        if (wsReconnectTimer) return;
        pendingBackfill = wsEverOpened;
        const d = wsReconnectDelayLocal;
        wsReconnectDelayLocal = Math.min(wsReconnectDelayLocal * 2, 15000);
        const jitter = Math.floor(d * 0.2 * Math.random());
        wsReconnectTimer = setTimeout(() => {
          wsReconnectTimer = null;
          if (document.hidden) return;
          connectWS();
        }, d + jitter);
      }
      function pushEvt(conv, e) {
        const key = conv == null ? "" : conv;
        const arr = evtLog[key] || (evtLog[key] = []);
        if (typeof e.seq === "number") {
          let lo = 0, hi = arr.length;
          while (lo < hi) {
            const mid = (lo + hi) >> 1;
            if (typeof arr[mid].seq === "number" && arr[mid].seq < e.seq) lo = mid + 1;
            else hi = mid;
          }
          if (arr[lo] && arr[lo].seq === e.seq) return false;
          arr.splice(lo, 0, e);
        } else {
          arr.push(e);
        }
        if (arr.length > 4000) arr.splice(0, arr.length - 4000);
        return true;
      }
      // 处理一条服务端事件（live 与 backfill 共用同一路径，保证渲染完全一致）
      function handleServerEvent(m) {
        const evConv = m.conversation_id == null ? "" : m.conversation_id;
        // 归属不在当前会话的事件只缓存、不渲染（多会话并发时 WS 是全客户端广播）
        if (evConv !== "" && evConv !== S.curConv) return;
        if (typeof m.seq === "number") setCursor(evConv, m.seq);
        if (m.event === "tool_call") {
          pushEvt(evConv, { kind: "tool_call", tool: m.tool, args: m.args, seq: m.seq });
          onToolCall(m.tool, m.args);
        } else if (m.event === "tool_result") {
          pushEvt(evConv, { kind: "tool_result", tool: m.tool, result: m.result, seq: m.seq });
          onToolResult(m.tool, m.result);
        } else if (m.event === "stream") {
          pushEvt(evConv, { kind: "stream", step: m.step, delta: m.delta, skind: m.kind, seq: m.seq });
          handleStream(m.step, m.delta, m.kind);
        } else if (m.event === "llm_response") {
          endThinking();
        } else if (m.event === "run_done") {
          onRunDoneRemote(evConv);
        } else if (m.event === "notice") {
          // 系统通知（压缩/裁剪等）同时落盘到历史 + 广播本事件；用 per-conv Set 按 seq 去重
          if (typeof m.seq === "number") {
            if (!noticeSeen[evConv]) noticeSeen[evConv] = new Set();
            if (noticeSeen[evConv].has(m.seq)) return;
            noticeSeen[evConv].add(m.seq);
          }
          addSysBubble(m.text);
        } else if (m.event === "ui_notice") {
          showToast(m.text);
        } else if (m.event === "ask_user") {
          showAsk(m.id, m.questions, m.conversation_id);
        } else if (m.event === "ask_close") {
          closeAsk(m.id);
        }
      }
      // backfillEvents 用 /web/api/events 拉取 after=cursor 之后的事件并重放。
      async function backfillEvents(convId, quiet) {
        if (!convId) return;
        if (backfilling) { pendingBackfill = true; return; }
        backfilling = true;
        try {
          const after = getCursor(convId);
          const j = await api("/web/api/events?conversation_id=" + encodeURIComponent(convId) + "&after=" + after);
          if (convId !== S.curConv) return;
          const list = (j && j.events) || [];
          const serverLive = !!(j && j.running && j.running_conv === convId);
          if (after === 0 && !serverLive && busyConv !== convId) {
            if (j && typeof j.last === "number") setCursor(convId, j.last);
            return;
          }
          if (list.length) {
            const live = (busyConv === convId || serverLive);
            if (convId === S.curConv && live) { if (!liveTurn) newTurn(); }
            list.forEach((m) => {
              if (typeof m.seq === "number") setCursor(convId, m.seq);
              handleServerEvent(m);
            });
            scrollLog();
            flashQuick("已补齐 " + list.length + " 条后台输出");
          }
          if (j && typeof j.last === "number") setCursor(convId, j.last);
          if (j && j.truncated && !quiet) {
            flashQuick("过程过长，早期部分已省略（完整内容见历史）");
          }
        } catch (e) {
          // 401/网络问题：忽略，下次重连再补
        } finally {
          backfilling = false;
          if (pendingBackfill) pendingBackfill = false;
        }
      }
      async function refreshAfterReconnect() {
        if (!S.authed) return;
        try { const j = await api("/web/api/conversations"); setConvs(j.conversations || []); } catch (e) {}
      }
      function onRunDoneRemote(convId) {
        if (busyConv === convId) { loadConvQuietly(convId); return; }
        if (convId && convId !== S.curConv) return;
        runningConv.value = null;
        runningConvs.delete(convId);
        evtLog[convId] = [];
        syncCurrentConv();
        drainPending();
      }
      async function restoreDraft(convId) {
        if (!convId || convId !== S.curConv) return;
        if (streamBuf) return;
        try {
          const j = await api("/web/api/draft?conversation_id=" + encodeURIComponent(convId));
          if (!j || !j.draft) return;
          if (convId !== S.curConv || streamBuf) return;
          if (!liveTurn) newTurn();
          const it = ensureReply();
          streamBuf = j.draft;
          it.text = streamBuf;
          it.html = md(streamBuf);
          it.raw = streamBuf;
          it.streaming = true;
          scrollLog();
          flashQuick("已恢复后台生成中的内容");
        } catch (e) {}
      }
      async function resumeConvIfRunning(convId) {
        try {
          const j = await api("/web/api/draft?conversation_id=" + encodeURIComponent(convId));
          if (!j || !j.running || j.running_conv !== convId) return;
          if (convId !== S.curConv) return;
          runningConv.value = convId;
          runningConvs.add(convId);
          newTurn();
          await backfillEvents(convId, true);
          await restoreDraft(convId);
        } catch (e) {}
      }
      async function reconcileBusy() {
        try {
          const j = await api("/web/api/status" + (S.curConv ? "?id=" + encodeURIComponent(S.curConv) : ""));
          const srvList = (j && Array.isArray(j.running_convs)) ? j.running_convs : null;
          const srvSet = srvList ? new Set(srvList) : new Set(j && j.running ? [(j.running_conv || "")] : []);
          const srvConv = (j && j.running_conv) || "";
          runningConvs.clear();
          srvSet.forEach((x) => runningConvs.add(x));
          runningConv.value = srvSet.size > 0 ? srvConv : null;
          let fixed = false;
          Array.from(busyConvs).forEach((was) => {
            if (srvSet.has(was)) return;
            busyConvs.delete(was);
            if (busyConv === was) busyConv = null;
            evtLog[was] = [];
            fixed = true;
            if (was === S.curConv) loadConvQuietly(was);
          });
          if (isConvRunningHere(S.curConv) && !liveTurn) newTurn();
          if (fixed) drainPending();
        } catch (e) {}
      }
      async function loadConvQuietly(id) {
        const keepStick = S.stickBottom;
        try { await selectConv(id); } finally { S.stickBottom = keepStick; }
      }
      async function syncCurrentConv() {
        if (syncing || !S.curConv) return;
        if (isConvRunningHere(S.curConv)) return;
        syncing = true;
        try {
          const j = await api("/web/api/conversations");
          setConvs(j.conversations || []);
          const mine = S.convs.find((c) => c.id === S.curConv);
          if (!mine) return;
          const stamp = mine.updated_at || "";
          if (renderedStamp[S.curConv] === stamp) return;
          await loadConvQuietly(S.curConv);
        } catch (e) {
        } finally { syncing = false; }
      }
      function resumeFromBackground() {
        if (!S.authed) return;
        const now = Date.now();
        if (now - lastResumeAt < 400) return;
        lastResumeAt = now;
        if (!ws || ws.readyState === WebSocket.CLOSED || ws.readyState === WebSocket.CLOSING) connectWS();
        backfillEvents(S.curConv, true);
        refreshAfterReconnect();
        reconcileBusy();
        setTimeout(syncCurrentConv, 500);
      }
      document.addEventListener("visibilitychange", () => { if (!document.hidden) resumeFromBackground(); });
      window.addEventListener("pageshow", (e) => { if (e.persisted) resumeFromBackground(); });
      window.addEventListener("online", resumeFromBackground);
      window.addEventListener("focus", () => { if (!document.hidden) resumeFromBackground(); });

      // ---------- 工具调用 / 思考 / 流式正文 ----------
      function endThinking() {
        if (thinkStep) { thinkStep.cursor = false; thinkStep = null; }
      }
      function onToolCall(tool, args) {
        endThinking();
        const t = ensureLiveTurn();
        t.steps.push({ k: "tool", tool: tool, args: compact(args, 160) });
        openProcRound(t);
        scrollStepsToEnd();
        scrollLog();
      }
      function onToolResult(tool, result) {
        const r = compact(result, 200);
        if (!r) return;
        const t = ensureLiveTurn();
        t.steps.push({ k: "res", text: r });
        scrollStepsToEnd();
        scrollLog();
      }
      function ensureReply(ts) {
        if (liveReply) return liveReply;
        const t = ensureLiveTurn();
        t.items.push(mkReplyItem("", ts, "assistant", "开阳"));
        liveReply = t.items[t.items.length - 1];
        return liveReply;
      }
      // 流式渲染节流：delta 只更新数据(streamBuf)并标记脏，每 STREAM_RENDER_MS 渲染一次
      function doStreamRender() {
        streamRenderPending = false; streamRenderTimer = null;
        lastStreamRenderAt = Date.now();
        if (!liveReply) return;
        liveReply.text = streamBuf;
        liveReply.html = md(streamBuf);
        liveReply.raw = streamBuf;
        liveReply.streaming = true;
        scrollLog();
      }
      function scheduleStreamRender() {
        streamRenderPending = true;
        if (streamRenderTimer) return;
        const wait = Math.max(0, STREAM_RENDER_MS - (Date.now() - lastStreamRenderAt));
        streamRenderTimer = setTimeout(() => {
          streamRenderTimer = null;
          if (streamRenderPending) doStreamRender();
        }, wait);
      }
      function cancelStreamRender() {
        if (streamRenderTimer) { clearTimeout(streamRenderTimer); streamRenderTimer = null; }
        streamRenderPending = false;
      }
      function handleStream(step, delta, kind) {
        if (!delta) return;
        const t = ensureLiveTurn();
        if (kind === "thinking") {
          if (!thinkStep) {
            t.steps.push({ k: "think", text: "", cursor: true });
            thinkStep = t.steps[t.steps.length - 1];
            openProcRound(t);
          }
          thinkStep.text = thinkStep.text + delta;
          scrollStepsToEnd();
          scrollLog();
          return;
        }
        endThinking();
        ensureReply();
        // 步骤切换（工具调用后模型重新输出）：不同步骤的回复之间补空行分隔
        if (streamBuf && step !== streamStep) streamBuf = streamBuf.replace(/\s+$/, "") + "\n\n";
        streamStep = step;
        streamBuf += delta;
        if (liveReply) liveReply.raw = streamBuf;
        scheduleStreamRender();
      }

      // ---------- ask_user_question 弹窗 ----------
      function qidOf(q, qi) { return q.id || ("q" + (qi + 1)); }
      function showAsk(id, questions, convId) {
        if (convId != null && convId !== "" && convId !== S.curConv) return;
        if (S.ask && S.ask.id === id) return;
        const qs = Array.isArray(questions) ? questions : [];
        if (!qs.length) return;
        S.ask = reactive({ id: id, conv: convId || "", questions: qs, picked: {}, free: {}, msg: "", busy: false });
      }
      function closeAsk(id) {
        if (!S.ask) return;
        if (id && S.ask.id !== id) return;
        S.ask = null;
      }
      function isPicked(q, qi, label) {
        if (!S.ask) return false;
        const arr = S.ask.picked[qidOf(q, qi)] || [];
        return arr.indexOf(label) >= 0;
      }
      function onPick(q, qi, label, ev) {
        if (!S.ask) return;
        const qid = qidOf(q, qi);
        if (q.multi_select) {
          const cur = S.ask.picked[qid] || (S.ask.picked[qid] = []);
          const idx = cur.indexOf(label);
          if (ev.target.checked && idx < 0) cur.push(label);
          if (!ev.target.checked && idx >= 0) cur.splice(idx, 1);
        } else {
          S.ask.picked[qid] = [label];
          // 单选：勾了选项就清掉「其他」里已填的自定义文本，避免两个答案打架（以最后一次操作为准）
          if (S.ask.free[qid]) S.ask.free[qid] = "";
        }
      }
      // onFreeInput 处理「其他」自由作答（有选项的题也允许）。
      // 单选：填了就按它作答 → 清掉已勾选项；多选：作为额外一项追加（与已勾选项共存）。
      function onFreeInput(q, qi, val) {
        if (!S.ask) return;
        const qid = qidOf(q, qi);
        S.ask.free[qid] = val;
        if (val && String(val).trim() && !q.multi_select) S.ask.picked[qid] = [];
      }
      // onAskEnter 弹窗内回车提交：输入法组合中（拼音选词）的回车不算提交
      function onAskEnter(e) {
        if (!e || e.isComposing || e.keyCode === 229) return;
        e.preventDefault();
        submitAsk();
      }
      async function submitAsk() {
        if (!S.ask || S.ask.busy) return;
        // 弹出后用户可能已切到别的会话：绝不能把 A 的选择提交到 B 的窗口里
        if (S.ask.conv && S.ask.conv !== S.curConv) {
          closeAsk();
          flashQuick("问题属于其他会话，请切回该会话作答");
          return;
        }
        const qs = S.ask.questions;
        const answers = [];
        for (let qi = 0; qi < qs.length; qi++) {
          const q = qs[qi];
          const qid = qidOf(q, qi);
          const opts = Array.isArray(q.options) ? q.options : [];
          if (opts.length === 0) {
            const txt = String(S.ask.free[qid] || "").trim();
            if (!txt) { S.ask.msg = "请填写第 " + (qi + 1) + " 个问题的回答"; return; }
            answers.push({ id: qid, value: txt });
            continue;
          }
          const picked = S.ask.picked[qid] || [];
          // 「其他」自填文本：单选时填了就按它作答（优先于选项）；
          // 多选时作为额外一项追加（与已勾选项共存）。
          const free = String(S.ask.free[qid] || "").trim();
          if (q.multi_select) {
            const vals = picked.slice();
            if (free) vals.push(free);
            if (!vals.length) { S.ask.msg = "请选择第 " + (qi + 1) + " 个问题的选项，或填写自定义答案"; return; }
            answers.push({ id: qid, value: vals[0], values: vals });
          } else {
            const val = free || picked[0] || "";
            if (!val) { S.ask.msg = "请选择第 " + (qi + 1) + " 个问题的选项，或填写自定义答案"; return; }
            answers.push({ id: qid, value: val });
          }
        }
        S.ask.busy = true;
        S.ask.msg = "提交中…";
        try {
          const j = await api("/web/api/answer", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ id: S.ask.id, answers: answers }),
          });
          if (j && j.ok === false) {
            closeAsk();
            flashQuick(j.reason === "already_answered" ? "该问题已被作答" : "问题已失效");
            return;
          }
          closeAsk();
          flashQuick("已提交选择");
        } catch (e) {
          if (S.ask) S.ask.msg = "提交失败: " + e.message;
        } finally {
          if (S.ask) S.ask.busy = false;
        }
      }
      async function restorePendingAsks() {
        try {
          const j = await api("/web/api/ask");
          const list = (j && j.pending) || [];
          for (const p of list) showAsk(p.id, p.questions, p.conversation_id);
        } catch (e) {}
      }

      // ---------- 排队（待发送消息） ----------
      function saveQueue() {
        try {
          const keep = S.queue.filter((x) => x.kind !== "steer");
          if (keep.length) localStorage.setItem("mizar-queue", JSON.stringify(keep));
          else localStorage.removeItem("mizar-queue");
        } catch (e) {}
      }
      function pruneStaleQueue() {
        const now = Date.now();
        const convIds = new Set(S.convs.map((c) => c.id));
        const kept = S.queue.filter((it) => {
          if (now - (it.ts || now) > QUEUE_TTL_MS) return false;
          if (it.conv && pruned && !convIds.has(it.conv)) return false;
          return true;
        });
        pruned = true;
        if (kept.length !== S.queue.length) { S.queue = kept; saveQueue(); }
      }
      function loadQueue() {
        try {
          const raw = localStorage.getItem("mizar-queue");
          if (!raw) return;
          const arr = JSON.parse(raw);
          if (Array.isArray(arr)) {
            const now = Date.now();
            arr.forEach((it) => {
              if (it && it.text) S.queue.push({
                id: ++queueSeq, text: it.text, conv: it.conv, ts: it.ts || now,
                kind: it.kind === "steer-pending" ? "queue" : (it.kind || "queue"),
              });
            });
          }
        } catch (e) {}
      }
      function pushQueue(text, conv, kind) {
        const id = ++queueSeq;
        S.queue.push({ id: id, text: text, conv: conv, ts: Date.now(), kind: kind || "queue" });
        saveQueue();
        return id;
      }
      function setQueueKind(id, kind) {
        const it = S.queue.find((x) => x.id === id);
        if (it) { it.kind = kind; saveQueue(); }
      }
      function dropQueue(id) {
        S.queue = S.queue.filter((x) => x.id !== id);
        saveQueue();
      }
      function queueBadgeCls(it) {
        return it.kind === "steer" ? "steer" : (it.kind === "steer-pending" ? "pending" : "");
      }
      function queueBadgeLabel(it) {
        return it.kind === "steer" ? "已注入" : (it.kind === "steer-pending" ? "注入中" : "排队");
      }
      function queueStale(it) {
        if (it.kind !== "queue") return "";
        const age = it.ts ? (Date.now() - it.ts) : 0;
        if (age <= 5 * 60 * 1000) return "";
        return "（" + (age > 3600e3 ? Math.round(age / 3600e3) + " 小时前" : Math.round(age / 60e3) + " 分钟前") + "发送）";
      }
      function onQueueModeChange() {
        lsSet("mizar-queue-mode", S.interruptMode ? "0" : "1");
      }

      // ---------- 发送 / 一轮对话 ----------
      async function send() {
        const rawText = (S.inputText || "").trim();
        const suffix = attachSuffix();
        // 只有附件、没有文字也允许发送（典型：贴一张图直接问"这是什么"）
        if (!rawText && !suffix) return;
        const text = suffix ? (rawText ? rawText + "\n\n" + suffix : suffix) : rawText;
        // /stop：立即停止当前任务
        // 前缀匹配：/stop 现在 这类带参数的也得拦住（原来只匹配精确一行，
        // 带参数会落到服务端 → 基座 agent 判定「没有运行任务」→ 假结论）。
        if (/^\/(stop|abort|停止|取消)(\s|$)/i.test(rawText)) {
          S.inputText = "";
          autoGrow();
          await requestStop();
          return;
        }
        historyList.push(text);
        historyIndex = historyList.length;
        historySaved = "";
        S.inputText = "";
        autoGrow();
        clearInputDraft();
        // 附件已随本条消息发出：先快照（本轮气泡要按它画缩略图），再清空预览
        const sentAttach = S.attachList.slice();
        if (S.attachList.length) S.attachList = [];
        const convId = S.curConv;
        // 打断/排队只在「本标签页确实在本会话发起了运行中一轮」时才允许 steer
        if (busyConvs.has(convId)) {
          if (!S.interruptMode || S.mode !== "agent") {
            pushQueue(text, convId, "queue");
            flashQuick(S.mode !== "agent"
              ? "普通对话无法中途注入，已排队，本轮结束后自动发送（切到 Agent 模式可打断）"
              : "已排队，本轮结束后自动发送");
            return;
          }
          const qid = pushQueue(text, convId, "steer-pending");
          try {
            const j = await api("/web/api/steer", {
              method: "POST", headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ content: text, conversation_id: convId }),
            });
            if (j && j.running === false) {
              setQueueKind(qid, "queue");
              flashQuick("本轮已结束，改为排队，稍后自动发送");
            } else {
              dropQueue(qid);
              addSteerMsg(convId, text, sentAttach);
              sealLiveReply(); // 之后的 AI 输出另起一条回复，显示在插话下面一行
              flashQuick("已注入当前任务，模型下一步即生效");
            }
          } catch (e) {
            setQueueKind(qid, "queue");
            flashQuick("注入失败，已改为排队，本轮结束后自动发送");
          }
          return;
        }
        await runTurn(text, undefined, sentAttach);
      }
      async function requestStop() {
        const convId = S.curConv;
        if (S.ask) closeAsk();
        // 先把本会话的排队消息清掉（停止后不应再自动补发）
        S.queue = S.queue.filter((x) => x.conv !== convId);
        saveQueue();
        let stopped = false;
        try {
          const j = await api("/web/api/abort", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ conversation_id: convId }),
          });
          stopped = !!(j && j.ok);
        } catch (e) {}
        if (stopped && busyConv === convId) flashQuick("已停止当前任务");
        else flashQuick(stopped ? "已发送停止请求（当前无运行任务）" : "停止失败");
      }
      async function runTurn(text, targetConv, attachments) {
        if (targetConv && targetConv !== S.curConv) S.curConv = targetConv;
        if (!S.curConv) await createConv();
        const myConv = S.curConv;
        newTurn();
        addUserMsg(text, undefined, attachments);
        scrollLogForce();
        evtLog[myConv] = [];
        busyConv = myConv;
        busyConvs.add(myConv);
        const item = S.convs.find((c) => c.id === myConv);
        if (item && (item.title === "新会话" || !item.title)) item.title = text.slice(0, 24);

        try {
          const j = await api(S.mode === "chat" ? "/web/api/chat" : "/web/api/run", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ conversation_id: myConv, message: text }),
          });
          if (S.curConv === myConv) {
            cancelStreamRender();
            if (j && j.aborted) {
              if (streamBuf) {
                const it = liveReply || ensureReply();
                it.text = streamBuf; it.html = md(streamBuf); it.raw = streamBuf;
                it.streaming = false; it.stopped = true;
              } else {
                const it = ensureReply();
                it.kind = "sys"; it.who = "系统";
                it.text = "⏹ 任务已停止"; it.html = ""; it.raw = "⏹ 任务已停止";
                it.streaming = false;
              }
            } else {
              const it = liveReply || ensureReply();
              const out = j.reply || streamBuf || "(空)";
              it.text = out;
              it.html = md(out);
              it.raw = j.reply || streamBuf || "";
              it.streaming = false;
            }
            // 斜杠命令可能改了服务端状态（/model /think /provider /config /cd …）：
            // 重拉一次 /web/api/me，否则头部模型标签、快捷参数行、设置面板全是旧值。
            // （2026-12-30 审计：此前只在登录/开设置/保存时才 setModelTag）
            if (j && j.command) refreshRuntimeState();
          }
        } catch (e) {
          if (e && e.status === 409) {
            // 本会话已有一轮在跑 / 服务端并发已满 → 当排队处理；回滚刚画的用户气泡与空 turn
            if (liveTurn) {
              const i = S.turns.indexOf(liveTurn);
              if (i >= 0) S.turns.splice(i, 1);
            }
            resetTurn();
            pushQueue(text, myConv, "queue");
            flashQuick("服务端正忙，已排队，稍后自动发送");
          } else if (S.curConv === myConv) {
            cancelStreamRender();
            const it = liveReply || ensureReply();
            if (!streamBuf) { it.kind = "error"; it.who = "错误"; it.raw = "⚠ " + e.message; }
            it.text = "⚠ " + e.message;
            it.html = md("⚠ " + e.message);
            it.streaming = false;
          }
        } finally { finish(myConv); }
      }
      function finish(myConv) {
        if (S.curConv === myConv) finalizeTurn();
        busyConvs.delete(myConv);
        if (busyConv === myConv) busyConv = null;
        runningConvs.delete(myConv);
        evtLog[myConv] = [];
        // 本轮结束后清理属于本会话的待处理项：
        //  steer → 已注入；steer-pending → 状态未确认，按「可能没生效」处理（宁可补发）
        const mine = S.queue.filter((it) => it.conv === myConv);
        S.queue = S.queue.filter((it) => it.conv !== myConv);
        const resend = mine.filter((it) => it.kind !== "steer");
        if (resend.length) S.queue = resend.concat(S.queue);
        saveQueue();
        nextTick(() => { if (inputEl.value) inputEl.value.focus(); });
        api("/web/api/conversations").then((j) => {
          setConvs(j.conversations || []);
          if (S.curConv === myConv) {
            const c = S.convs.find((x) => x.id === myConv);
            if (c) renderedStamp[myConv] = c.updated_at || "";
          }
        }).catch(() => {});
        // 自动标题由服务端异步生成（小模型），稍后再拉一次即可显示新标题
        setTimeout(() => {
          api("/web/api/conversations").then((j) => setConvs(j.conversations || [])).catch(() => {});
        }, 4000);
        drainPending();
      }
      function drainPending() {
        if (draining) return;
        if (isConvRunningHere(S.curConv)) return;
        const items = S.queue.filter((it) => it.conv === S.curConv && it.kind !== "steer");
        if (!items.length) return;
        S.queue = S.queue.filter((it) => !(it.conv === S.curConv && it.kind !== "steer"));
        saveQueue();
        draining = true;
        runTurn(items.map((it) => it.text).join("\n"), S.curConv).finally(() => { draining = false; });
      }

      // ---------- 输入区 ----------
      let composerCompactInit = false;
      (function initComposerCompact() {
        try {
          const v = localStorage.getItem("mizar-composer-compact");
          if (v === "0") composerCompactInit = false;
          else if (v === "1") composerCompactInit = true;
          else composerCompactInit = isMobile();
        } catch (e) { composerCompactInit = !isMobile(); }
        S.composerCompact = composerCompactInit;
      })();
      function applyComposerCompact(compact) {
        S.composerCompact = compact;
        lsSet("mizar-composer-compact", compact ? "1" : "0");
        nextTick(() => autoGrow());
      }
      function toggleComposerCompact() { applyComposerCompact(!S.composerCompact); }
      // 输入框自适应高度：随内容长高（到 max 后内部滚动），清空/发送后回落。
      function autoGrow() {
        const el = inputEl.value;
        if (!el) return;
        if (S.composerCompact) { el.style.height = ""; return; }
        const cs = getComputedStyle(el);
        const minH = parseFloat(cs.minHeight) || 0;
        const maxH = parseFloat(cs.maxHeight) || 320;
        el.style.height = "auto";
        const h = Math.min(maxH, Math.max(minH, el.scrollHeight + 2));
        el.style.height = h + "px";
        el.style.overflowY = el.scrollHeight > maxH ? "auto" : "hidden";
      }
      function insertAtCursor(txt) {
        const el = inputEl.value;
        if (!el) { S.inputText = (S.inputText || "") + txt; return; }
        const start = el.selectionStart == null ? el.value.length : el.selectionStart;
        const end = el.selectionEnd == null ? el.value.length : el.selectionEnd;
        const v = el.value.slice(0, start) + txt + el.value.slice(end);
        S.inputText = v;
        nextTick(() => { el.selectionStart = el.selectionEnd = start + txt.length; autoGrow(); });
      }
      function onInputInput() {
        autoGrow();
        if (draftSaveTimer) clearTimeout(draftSaveTimer);
        draftSaveTimer = setTimeout(() => {
          try {
            if (S.inputText) localStorage.setItem(draftKey(S.curConv), S.inputText);
            else localStorage.removeItem(draftKey(S.curConv));
          } catch (e) {}
        }, 300);
      }
      function draftKey(conv) { return "mizar-draft-" + (conv || ""); }
      function restoreInputDraft() {
        try {
          const v = localStorage.getItem(draftKey(S.curConv)) || "";
          if (v && !S.inputText) { S.inputText = v; nextTick(() => autoGrow()); }
        } catch (e) {}
      }
      function clearInputDraft() {
        try { localStorage.removeItem(draftKey(S.curConv)); } catch (e) {}
      }
      function onInputKeydown(e) {
        // IME 组合中（拼音/五笔选词那一下）按 Enter 不能发送：e.isComposing 或
        // keyCode 229 都是「正在组合」的信号，此时 Enter 是「上屏」不是「提交」。
        // 2026-12-30 审计：此前没有这个判断，中文输入法按回车就把半截文字发出去了。
        if (e.isComposing || e.keyCode === 229) return;
        // Tab：按当前候选补全斜杠命令（TUI 有 cmdcomplete，WebUI 之前什么都没有）
        if (e.key === "Tab" && cmdCands.value.length) {
          e.preventDefault();
          pickCommand(cmdCands.value[0]);
          return;
        }
        if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(); return; }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          if (historyIndex > 0) {
            historySaved = S.inputText;
            historyIndex--;
            S.inputText = historyList[historyIndex] || "";
            nextTick(() => autoGrow());
          }
        } else if (e.key === "ArrowDown") {
          e.preventDefault();
          if (historyIndex < historyList.length) {
            historyIndex++;
            if (historyIndex >= historyList.length) S.inputText = historySaved;
            else S.inputText = historyList[historyIndex] || "";
            nextTick(() => autoGrow());
          }
        }
      }
      function onInputPaste(e) {
        const cd = e.clipboardData;
        if (!cd) return;
        const files = cd.files;
        if (!files || !files.length) return;   // 纯文本粘贴交给浏览器默认行为
        e.preventDefault();
        const txt = cd.getData && cd.getData("text/plain");
        if (txt) insertAtCursor(txt);
        uploadFiles(files, { attach: true });
      }

      // ---------- 附件（粘贴/拖入/📎 → 随消息发送） ----------
      function attachSuffix() {
        if (!S.attachList.length) return "";
        return S.attachList.map((a) => "@file:" + a.path).join("\n");
      }
      function addAttachments(conv, saved) {
        (saved || []).forEach((f) => {
          if (!f || !f.path) return;
          const nm = f.name || (f.path.split("/").pop());
          S.attachList.push({
            name: nm, path: f.path, size: f.size || 0,
            isImg: isImageName(nm), url: attachURL(conv, nm),
          });
        });
      }
      function removeAttach(idx) {
        S.attachList.splice(idx, 1);
        nextTick(() => { if (inputEl.value) inputEl.value.focus(); });
      }
      function pickAttach() { if (fileInputEl.value) fileInputEl.value.click(); }
      function onFileInputChange() {
        if (fileInputEl.value) {
          uploadFiles(fileInputEl.value.files, { attach: true });
          fileInputEl.value.value = "";
        }
      }
      function onComposerDrop(e) {
        S.dragOver = false;
        if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) {
          uploadFiles(e.dataTransfer.files, { attach: true });
        }
      }
      function setProgress(pct) {
        S.wsProgress = pct == null ? null : Math.max(0, Math.min(100, pct));
      }
      async function ensureConv() {
        if (!S.curConv) await createConv();
        return S.curConv;
      }
      function uploadFiles(files, opts) {
        const attach = !!(opts && opts.attach);
        const list = Array.from(files || []).filter((f) => f && typeof f.size === "number");
        if (!list.length) return;
        if (S.uploading) { flashQuick("正在上传，请稍候"); return; }
        ensureConv().then((conv) => {
          if (!conv) return;
          S.uploading = true;
          S.wsUploadMsg = "上传中…";
          setProgress(0);
          const fd = new FormData();
          list.forEach((f) => fd.append("file", f));
          const xhr = new XMLHttpRequest();
          const upURL = "/web/api/workspace/upload?conversation_id=" + encodeURIComponent(conv) +
            (attach ? "&attach=1" : "");
          xhr.open("POST", upURL);
          xhr.upload.onprogress = (ev) => {
            if (!ev.lengthComputable) return;
            const pct = Math.round(ev.loaded / ev.total * 100);
            setProgress(pct);
            S.wsUploadMsg = "上传中 " + pct + "%";
          };
          xhr.onload = () => {
            S.uploading = false;
            setProgress(null);
            let j = null;
            try { j = JSON.parse(xhr.responseText || "{}"); } catch (e) {}
            if (xhr.status < 200 || xhr.status >= 300 || !j || j.ok !== true) {
              const msg = (j && (j.error || j.message)) || ("上传失败（HTTP " + xhr.status + "）");
              S.wsUploadMsg = "✗ " + msg;
              flashQuick("上传失败：" + msg);
              return;
            }
            const names = (j.files || []).map((f) => f.name).join("、");
            S.wsUploadMsg = "✓ 已上传 " + (j.files || []).length + " 个文件";
            if (attach) {
              addAttachments(conv, j.files);
              const imgCount = (j.files || []).filter((f) => isImageName(f.name)).length;
              if (imgCount && j.image_vision === false) {
                flashQuick("已附加 " + (j.files || []).length + " 个文件；图片识别未开启，" +
                  "配置 image_read=true 后模型才能直接看图");
              } else {
                flashQuick("已附加 " + (j.files || []).length + " 个文件，发送时随消息一起带上");
              }
              nextTick(() => { if (inputEl.value) inputEl.value.focus(); });
            } else {
              flashQuick("已上传：" + names);
              if (conv === S.curConv && j.notice) addUserMsg(j.notice);
            }
            wsRefresh();
            api("/web/api/conversations").then((r) => setConvs(r.conversations || [])).catch(() => {});
          };
          xhr.onerror = () => {
            S.uploading = false;
            setProgress(null);
            S.wsUploadMsg = "✗ 网络错误";
            flashQuick("上传失败：网络错误");
          };
          xhr.send(fd);
        });
      }

      // ---------- 工作空间面板 ----------
      function wsDownloadUrl(name) {
        return "/web/api/workspace/download?conversation_id=" + encodeURIComponent(S.curConv) +
          "&name=" + encodeURIComponent(name);
      }
      async function wsRefresh() {
        if (!S.wsOpen) return;
        if (!S.curConv) {
          S.wsRoot = ""; S.wsFiles = [];
          S.wsEmptyText = "先选择或新建一个会话。";
          return;
        }
        const conv = S.curConv;
        try {
          const j = await api("/web/api/workspace/files?conversation_id=" + encodeURIComponent(conv));
          if (conv !== S.curConv) return;
          S.wsRoot = j.root || "";
          const files = j.files || [];
          S.wsFiles = files;
          S.wsEmptyText = files.length ? "" : "还没有文件。点「上传文件」或把文件拖进来。";
        } catch (e) {
          S.wsFiles = [];
          S.wsEmptyText = "读取失败：" + e.message;
        }
      }
      function openWsPanel() { S.wsOpen = true; wsRefresh(); }
      function pickWsFiles() { if (wsFileInputEl.value) wsFileInputEl.value.click(); }
      function onWsFileInputChange() {
        if (wsFileInputEl.value) {
          uploadFiles(wsFileInputEl.value.files);
          wsFileInputEl.value.value = "";
        }
      }
      function onWsDrop(e) {
        S.wsDragOver = false;
        if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) uploadFiles(e.dataTransfer.files);
      }
      async function wsDelete(name) {
        if (!confirm("删除工作空间文件 " + name + "？")) return;
        try {
          await api("/web/api/workspace/file?conversation_id=" + encodeURIComponent(S.curConv) +
            "&name=" + encodeURIComponent(name), { method: "DELETE" });
          flashQuick("已删除 " + name);
          wsRefresh();
        } catch (e) { flashQuick("删除失败：" + e.message); }
      }

      // ---------- 设置面板 ----------
      function loadSettings(s) {
        curSettings = s || {};
        S.setModel = curSettings.model || "";
        S.setThinking = curSettings.thinking || "auto";
        S.setMaxTokens = curSettings.max_tokens || "";
        S.setMaxHistory = curSettings.max_history || 50;
        S.setTitleModel = curSettings.title_model || "";
        S.setWorkspaceRoot = curSettings.workspace_root || "";
        S.setCacheMiss = curSettings.show_cache_miss ? "1" : "";
        S.setSystem = curSettings.system || "";
        // 快捷行同步
        S.qkModel = curSettings.model || "";
        S.qkThinking = curSettings.thinking || "auto";
        S.tempTouched = curSettings.temperature != null;
        S.toppTouched = curSettings.top_p != null;
        S.setTemp = S.tempTouched ? curSettings.temperature : 0.7;
        S.setTopp = S.toppTouched ? curSettings.top_p : 1;
      }
      function openSettings() {
        api("/web/api/settings").then((j) => { loadSettings(j.settings); setModelTag(j.model); }).catch(() => {});
        loadProviders();
        api("/web/api/workspace/root").then((j) => {
          S.wsRootHint = j.is_default ? ("当前生效：" + j.root + "（默认）") : ("当前生效：" + j.root);
        }).catch(() => {});
        resetCleanState();
        loadWsUsage();
        S.settingsMsg = "";
        S.settingsOpen = true;
      }
      function clearTemp() { S.tempTouched = false; S.setTemp = 0.7; }
      function clearTopp() { S.toppTouched = false; S.setTopp = 1; }
      // ---------- 资产面板：技能 / 插件 / A2A / 技能市场 ----------
      const assetTabs = [{ id: "skills", label: "技能" }, { id: "plugins", label: "插件" },
        { id: "a2a", label: "A2A" }, { id: "market", label: "技能市场" }];
      function openAssets() {
        S.assetsOpen = true;
        S.assetMsg = "";
        switchAssetTab(S.assetsTab || "skills");
      }
      function switchAssetTab(tab) {
        S.assetsTab = tab;
        S.assetMsg = "";
        if (tab === "skills") loadSkills();
        else if (tab === "plugins") loadPlugins();
        else if (tab === "a2a") loadA2a();
        else marketSearch();
      }
      async function loadSkills() {
        S.assetMsg = "加载中…";
        try {
          const j = await api("/web/api/skills" + (S.skillQ ? ("?q=" + encodeURIComponent(S.skillQ)) : ""));
          S.skills = j.skills || [];
          S.assetMsg = "共 " + (j.total || S.skills.length) + " 个技能";
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function toggleSkill(sk) {
        try {
          await api("/web/api/skills", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ name: sk.name, disabled: !sk.disabled }),
          });
          S.assetMsg = (sk.disabled ? "✓ 已启用 " : "✓ 已禁用 ") + sk.name;
          loadSkills();
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function loadPlugins() {
        S.assetMsg = "加载中…";
        try {
          const j = await api("/web/api/plugins");
          S.plugins = j.plugins || [];
          S.assetMsg = "共 " + (j.total || S.plugins.length) + " 个插件";
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function togglePlugin(p) {
        try {
          await api("/web/api/plugins", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ name: p.name, disabled: !p.disabled }),
          });
          S.assetMsg = (p.disabled ? "✓ 已启用 " : "✓ 已禁用 ") + p.name;
          loadPlugins();
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function reloadAllPlugins() {
        S.assetMsg = "重载中…";
        try {
          const j = await api("/web/api/plugins", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ action: "reload" }),
          });
          S.assetMsg = "✓ " + (j.message || "已重载");
          loadPlugins();
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function loadA2a() {
        S.assetMsg = "加载中…";
        try {
          S.a2a = await api("/web/api/a2a");
          S.assetMsg = "";
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function a2aPost(action, value) {
        try {
          const j = await api("/web/api/a2a", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ action: action, value: value }),
          });
          S.assetMsg = "✓ " + (j.message || "已切换");
          loadA2a();
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      function setA2aMode(v) { a2aPost("mode", v); }
      function setA2aInput(v) { a2aPost("input", v); }
      async function markA2aRead(m) {
        // 复用现有斜杠命令：/a2a read <id 前缀>（状态由 a2a.ts 自己维护，避免并发写同一文件）
        try {
          const j = await api(S.mode === "chat" ? "/web/api/chat" : "/web/api/run", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ conversation_id: S.curConv || "", message: "/a2a read " + (m.id || "").slice(0, 8) }),
          });
          S.assetMsg = (j && j.reply) || "已标已读";
          loadA2a();
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function marketSearch() {
        S.assetMsg = "搜索中…";
        try {
          const j = await api("/web/api/market" + (S.marketQ ? ("?q=" + encodeURIComponent(S.marketQ)) : ""));
          S.marketRows = j.rows || [];
          S.assetMsg = "共 " + S.marketRows.length + " 条";
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }
      async function marketInstall(row) {
        S.assetMsg = "安装中…（可能要几十秒）";
        try {
          const j = await api("/web/api/market", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ target: row.slug || row.name }),
          });
          S.assetMsg = (j && j.message) || "✓ 已安装";
        } catch (e) { S.assetMsg = "✗ " + e.message; }
      }

      async function refreshModels() {
        S.modelHint = "拉取中…";
        try {
          const j = await api("/web/api/models");
          S.modelList = j.models || [];
          S.modelHint = j.error ? ("拉取失败：" + j.error) : ("共 " + (j.models || []).length + " 个模型，可下拉选择");
        } catch (e) { S.modelHint = "拉取失败：" + e.message; }
      }
      // 保存设置：只 POST 本次要改的字段，服务端做局部合并。
      // 此前是 Object.assign({}, curSettings, patch) 整份提交 —— curSettings 只在
      // 登录/开设置/保存时刷新，斜杠命令或切供应商之后它已过期，于是「改一下思考等级
      // 就把模型写回旧值」（2026-12-30 审计）。
      async function saveSettings(patch) {
        const j = await api("/web/api/settings", {
          method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch || {}),
        });
        curSettings = j.settings || curSettings;
        setModelTag(j.model);
        // 上下文窗口配置冲突提示（供应商覆盖 vs 全局）——服务端随保存响应下发。
        if (j && Array.isArray(j.warnings) && j.warnings.length) {
          showToast("⚠ " + j.warnings.join("；"));
        }
        return j;
      }
      async function saveSettingsForm() {
        const v = {
          model: String(S.setModel || "").trim(),
          thinking: S.setThinking,
          max_tokens: parseInt(S.setMaxTokens || "0", 10) || 0,
          max_history: parseInt(S.setMaxHistory || "50", 10) || 50,
          title_model: String(S.setTitleModel || "").trim(),
          workspace_root: String(S.setWorkspaceRoot || "").trim(),
          show_cache_miss: S.setCacheMiss === "1",
          system: S.setSystem,
        };
        // 未触碰 = 显式传 null（清掉服务端那份覆盖、回到默认），不能省略 ——
        // 省略时服务端保持旧值，「用默认值」按钮等于没反应（2026-12-30 审计）。
        v.temperature = S.tempTouched ? parseFloat(S.setTemp) : null;
        v.top_p = S.toppTouched ? parseFloat(S.setTopp) : null;
        S.settingsMsg = "保存中…";
        try {
          await saveSettings(v);
          S.qkModel = curSettings.model || "";
          S.qkThinking = curSettings.thinking || "auto";
          S.settingsMsg = "✓ 已保存并应用";
          setTimeout(() => { S.settingsOpen = false; }, 600);
        } catch (e) { S.settingsMsg = "✗ " + e.message; }
      }
      async function quickSave(patch) {
        flashQuick("保存中…");
        try {
          await saveSettings(patch);
          // 以服务端回吐的合并结果为准（空模型/思考等级会被服务端补成运行时值）
          S.qkModel = curSettings.model || "";
          S.qkThinking = curSettings.thinking || "auto";
          S.setModel = curSettings.model || "";
          S.setThinking = curSettings.thinking || "auto";
          flashQuick("✓ 已应用");
        } catch (e) { flashQuick("✗ " + e.message); }
      }

      // ---------- 工作空间占用统计与清理 ----------
      function loadWsUsage() {
        api("/web/api/workspace/usage").then((j) => {
          if (!j || !j.ok) { S.wsUsageLine = "统计失败"; return; }
          const live = (j.dirs || []).filter((d) => d.conv_live).length;
          const orphan = (j.dirs || []).length - live;
          let s = "共 " + fmtBytes(j.total_bytes) + " / " + (j.dir_count || 0) + " 个会话目录（" +
            (j.file_count || 0) + " 个文件）";
          if (orphan > 0) s += "，其中 " + orphan + " 个目录的会话已删除";
          S.wsUsageLine = s;
        }).catch(() => { S.wsUsageLine = "统计失败"; });
      }
      function resetCleanState() {
        S.cleanCandidates = [];
        cleanDaysUsed = 0;
        S.cleanHint = "";
      }
      async function cleanScan() {
        const days = Math.max(1, parseInt(S.cleanDays, 10) || 30);
        S.cleanHint = "扫描中…";
        resetCleanState();
        S.cleanHint = "扫描中…";
        try {
          const j = await api("/web/api/workspace/cleanup", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ days: days, dry_run: true }),
          });
          const rm = (j && j.removed) || [];
          const skipped = (j && j.skipped) || [];
          S.cleanCandidates = rm;
          cleanDaysUsed = days;
          if (!rm.length) {
            S.cleanHint = "没有「最后活跃早于 " + days + " 天」的目录，无需清理。" +
              (skipped.length ? "（跳过 " + skipped.length + " 个：" + skipped.map((x) => x.reason).join("/") + "）" : "");
            return;
          }
          const lines = rm.slice(0, 20).map((d) =>
            (d.conv_live ? "" : "[会话已删] ") + d.conv_id.slice(0, 12) + "… " + fmtBytes(d.bytes) + " / " + d.age_days + " 天前");
          if (rm.length > 20) lines.push("…另有 " + (rm.length - 20) + " 个");
          S.cleanHint = "将删除 " + rm.length + " 个目录，合计 " + fmtBytes(j.freed_bytes) + "：\n" +
            lines.join("\n") + "\n⚠ 不可恢复。确认无误请点「确认清理」。";
        } catch (e) {
          S.cleanHint = "扫描失败：" + e.message;
        }
      }
      async function cleanDo() {
        if (!S.cleanCandidates.length) return;
        const n = S.cleanCandidates.length;
        const total = S.cleanCandidates.reduce((a, d) => a + (d.bytes || 0), 0);
        if (!confirm("确定删除 " + n + " 个目录（" + fmtBytes(total) + "）？\n其中的上传文件与图片会一并删除，不可恢复。")) return;
        S.cleanHint = "清理中…";
        try {
          const j = await api("/web/api/workspace/cleanup", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ days: cleanDaysUsed, dry_run: false }),
          });
          const ok = (j && j.removed) || [];
          const skipped = (j && j.skipped) || [];
          S.cleanHint = "✓ 已清理 " + ok.length + " 个目录，释放 " + fmtBytes((j && j.freed_bytes) || 0) +
            (skipped.length ? "；跳过 " + skipped.length + " 个（" + skipped.map((x) => x.reason).join("/") + "）" : "");
          resetCleanState();
          loadWsUsage();
          S.cleanHint = "✓ 已清理 " + ok.length + " 个目录";
        } catch (e) {
          S.cleanHint = "清理失败：" + e.message;
        }
      }

      // ---------- 供应商收藏夹 ----------
      async function loadProviders() {
        try { renderProviders(await api("/web/api/providers")); }
        catch (e) { S.providerHint = "加载失败：" + e.message; }
      }
      function renderProviders(j) {
        const list = j.providers || [];
        S.providerList = list;
        if (j.active) S.providerSel = j.active;
        else if (!list.some((p) => p.name === S.providerSel)) S.providerSel = "";
        const cur = j.current || {};
        S.providerCurrent = "当前生效：" + (cur.base_url || "—") + (cur.model ? "  ·  " + cur.model : "");
        S.providerHint = list.length ? ("共 " + list.length + " 个收藏") : "";
      }
      async function providerAction(body, okMsg) {
        S.providerHint = "处理中…";
        try {
          const j = await api("/web/api/providers", {
            method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify(body),
          });
          renderProviders(j);
          S.providerHint = okMsg;
          if (j.current && j.current.model) {
            setModelTag(j.current.model);
            S.qkModel = j.current.model;
            S.setModel = j.current.model;
          }
          return j;
        } catch (e) {
          S.providerHint = "✗ " + e.message;
          return null;
        }
      }
      async function providerAdd() {
        const name = String(S.pvName || "").trim(), url = String(S.pvURL || "").trim();
        if (!name || !url) { S.providerHint = "名称与 baseURL 必填"; return; }
        const j = await providerAction({
          action: "add", name, base_url: url,
          api_key: String(S.pvKey || "").trim(), model: String(S.pvModel || "").trim(),
        }, "✓ 已收藏");
        if (j) { S.pvKey = ""; S.pvName = ""; S.pvURL = ""; S.pvModel = ""; }
      }
      async function providerUseSel() {
        const name = S.providerSel;
        if (!name) { S.providerHint = "请先选择一个供应商"; return; }
        await providerAction({ action: "use", name: name }, "✓ 已切换到 " + name);
      }
      async function providerDelSel() {
        const name = S.providerSel;
        if (!name) { S.providerHint = "请先选择一个供应商"; return; }
        if (!confirm("删除供应商 " + name + "？（不影响当前生效配置）")) return;
        await providerAction({ action: "del", name: name }, "✓ 已删除 " + name);
      }
      function onProviderSelect() {
        const p = S.providerList.find((x) => x.name === S.providerSel);
        if (p) {
          S.pvName = p.name;
          S.pvURL = p.base_url;
          S.pvModel = p.model || "";
          S.pvKey = "";
        }
      }

      // ---------- 浏览器标题 ----------
      watch(
        () => [S.curConv, S.convs.map((c) => c.id + "|" + (c.title || "")).join(","), baseTitle],
        applyBrowserTitle
      );

      // ---------- 启动 ----------
      fetch("/web/api/version", { credentials: "same-origin" })
        .then((r) => (r.ok ? r.json() : null))
        .then((j) => { if (j && j.version) applyVersion(j.version); })
        .catch(() => {});
      S.mode = "chat";
      checkAuth();

      // ---------- 暴露给模板 ----------
      return Object.assign(toRefs(S), {
        // DOM refs
        logEl, procBodyEl, inputEl, fileInputEl, wsFileInputEl,
        // computed
        inputPlaceholder, procRounds, procInfo, queueMine, queueHead, abortVisible, askTitle,
        // 通用
        fmtConvTime, fmtSize, replyHtml,
        // 登录
        doLogin, doLogout,
        // 侧栏 / 主题
        toggleTheme, togglePin, toggleSidebar, closeSidebar,
        // 会话
        selectConv, createConv, delConv, renameConv, setMode,
        // 历史
        loadOlderHistory,
        // 滚动 / 过程面板
        onLogScroll, scrollLogForce, onLogClick, copyMsg, copyVersion,
        toggleProcPanel, onProcScroll, onStepsAutoScrollChange, onQueueModeChange,
        // 日志区事件
        openLightbox,
        // ask 弹窗
        qidOf, isPicked, onPick, onFreeInput, onAskEnter, submitAsk,
        // 队列
        dropQueue, queueBadgeCls, queueBadgeLabel, queueStale,
        // 输入区
        send, requestStop, onInputKeydown, onInputPaste, onInputInput,
        toggleComposerCompact, removeAttach, pickAttach, onFileInputChange, onComposerDrop,
        // 工作空间
        openWsPanel, wsDownloadUrl, wsDelete, pickWsFiles, onWsFileInputChange, onWsDrop,
        // 设置
        openSettings, clearTemp, clearTopp, refreshModels, saveSettingsForm, quickSave,
        // 资产面板
        cmdCands, pickCommand, loadCommands,
        assetTabs, openAssets, switchAssetTab, loadSkills, toggleSkill, loadPlugins, togglePlugin,
        reloadAllPlugins, loadA2a, setA2aMode, setA2aInput, markA2aRead, marketSearch, marketInstall,
        resetCleanState, cleanScan, cleanDo,
        providerAdd, providerUseSel, providerDelSel, onProviderSelect,
      });
    },
  });

  app.mount("#root");
})();
