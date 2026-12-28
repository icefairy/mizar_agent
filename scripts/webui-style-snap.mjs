// WebUI 样式快照：用 headless Chrome(CDP) 抓各状态下全页元素的计算样式，
// 用于「CSS/Tailwind 改动前后零差异」核对（配合 scripts/webui-style-diff.py）。
//
// 用法:
//   1) 起服务:  /tmp/mizar-vue --serve --addr 127.0.0.1:3098
//   2) 起 headless chrome:
//        google-chrome --headless=new --no-sandbox --disable-gpu \
//          --remote-debugging-port=9333 --user-data-dir=/tmp/chrome-vue about:blank &
//   3) node scripts/webui-style-snap.mjs .tmpbuild/style-base.json
//   4) 改完样式后重跑一遍存到另一个文件，再
//        python3 scripts/webui-style-diff.py .tmpbuild/style-base.json .tmpbuild/style-new.json
//
// 覆盖 6 个状态：登录页 / 主界面 / 设置弹窗 / 工作空间弹窗 / 深色主题 / 移动端 400px 视口。
// 会清 cookie + 清浏览器缓存（静态资源有 max-age=3600，不清会抓到旧 CSS）。
// env: MIZAR_WEB_BASE（默认 http://127.0.0.1:3098）、CDP（默认 http://127.0.0.1:9333）、
//      MIZAR_WEB_PASS（默认 Ice_2026）；账号固定 admin。
import fs from "node:fs";
import path from "node:path";

const CDP = process.env.CDP || "http://127.0.0.1:9333";
const BASE = process.env.MIZAR_WEB_BASE || "http://127.0.0.1:3098";
const PASS = process.env.MIZAR_WEB_PASS || "Ice_2026";
const OUT = process.argv[2] || ".tmpbuild/webui-style-snap.json";
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const PROPS = [
  "display", "position", "flexDirection", "alignItems", "justifyContent", "alignSelf", "flexGrow", "flexShrink",
  "flexBasis", "flexWrap", "gap", "rowGap", "columnGap", "width", "height",
  "paddingTop", "paddingRight", "paddingBottom", "paddingLeft",
  "marginTop", "marginRight", "marginBottom", "marginLeft",
  "borderTopWidth", "borderTopStyle", "borderTopColor", "borderRightWidth", "borderBottomWidth", "borderLeftWidth",
  "borderTopLeftRadius", "borderTopRightRadius", "borderBottomRightRadius", "borderBottomLeftRadius",
  "backgroundColor", "color", "fontSize", "fontWeight", "fontStyle", "lineHeight", "letterSpacing",
  "textAlign", "whiteSpace", "overflowX", "overflowY", "opacity", "cursor", "boxShadow", "zIndex",
  "maxWidth", "maxHeight", "minWidth", "minHeight", "textOverflow", "transform", "outline", "verticalAlign",
  "listStyleType", "wordBreak", "overflowWrap", "boxSizing", "order", "top", "left", "right", "bottom",
  "textDecorationLine", "textTransform", "pointerEvents", "userSelect", "fontFamily",
];

const SNAP_FN = `(() => {
  const PROPS = ${JSON.stringify(PROPS)};
  const out = {};
  const walk = (el, path) => {
    const cs = getComputedStyle(el);
    const rec = {};
    for (const p of PROPS) rec[p] = cs[p];
    out[path] = rec;
    let i = 0;
    for (const ch of el.children) {
      walk(ch, path + "/" + i + ":" + ch.tagName.toLowerCase());
      i++;
    }
  };
  walk(document.body, "body");
  return JSON.stringify(out);
})()`;

async function main() {
  const list = await (await fetch(CDP + "/json/list")).json();
  const t = list.find((x) => x.type === "page");
  const ws = new WebSocket(t.webSocketDebuggerUrl);
  let id = 0;
  const pend = new Map();
  ws.addEventListener("message", (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && pend.has(m.id)) { const p = pend.get(m.id); pend.delete(m.id); m.error ? p.rej(new Error(JSON.stringify(m.error))) : p.res(m.result); }
  });
  await new Promise((res) => ws.addEventListener("open", res));
  const send = (method, params) => { const i = ++id; ws.send(JSON.stringify({ id: i, method, params: params || {} })); return new Promise((res, rej) => pend.set(i, { res, rej })); };
  const ev = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error("eval: " + JSON.stringify(r.exceptionDetails).slice(0, 400));
    return r.result.value;
  };

  await send("Runtime.enable"); await send("Page.enable"); await send("Network.enable");
  await send("Network.clearBrowserCache");

  const result = { states: {} };
  const snap = async (name) => { result.states[name] = JSON.parse(await ev(SNAP_FN)); };

  // ---- 登录页 ----
  await send("Network.clearBrowserCookies");
  await send("Network.clearBrowserCache");
  await send("Page.navigate", { url: BASE + "/web/" });
  await sleep(1800);
  await snap("login");

  // ---- 登录后主界面 ----
  await ev(`(async () => { await fetch('/web/api/login', {method:'POST', headers:{'Content-Type':'application/json'}, credentials:'same-origin', body: JSON.stringify({username:'admin', password:'${PASS}'})}); return 1; })()`);
  await send("Page.navigate", { url: BASE + "/web/" });
  await sleep(1800);

  // 选一个内容最多的会话（确定性）：写 last-conv 到 localStorage 后重载，应用自动选中它
  const pick = await ev(`(async () => {
    const r = await fetch('/web/api/conversations', {credentials:'same-origin'});
    const j = await r.json();
    let best = null;
    for (const c of (j.conversations||[]).slice(0, 12)) {
      const r2 = await fetch('/web/api/conversation?id=' + encodeURIComponent(c.id) + '&limit=200', {credentials:'same-origin'});
      const j2 = await r2.json();
      const n = ((j2.conversation||{}).messages || []).length;
      if (!best || n > best.n) best = {id: c.id, title: c.title, n};
    }
    if (best) localStorage.setItem('mizar-last-conv', best.id);
    return JSON.stringify(best || {});
  })()`);
  result.pickedConv = packPick(pick);
  await send("Page.navigate", { url: BASE + "/web/" });
  // 等历史渲染完并稳定（连续 700ms turn 数不变）
  let prev = -1;
  for (let i = 0; i < 60; i++) {
    await sleep(250);
    const cur = await ev("document.querySelectorAll('#log .turn').length");
    if (cur > 0 && cur === prev) break;
    prev = cur;
  }
  await sleep(600);
  await snap("main");

  // ---- 设置弹窗 ----
  await ev(`document.getElementById('settingsBtn').click(); 1`);
  await sleep(900);
  await snap("settings");

  // ---- 工作空间弹窗 ----
  await ev(`document.getElementById('settingsClose').click(); document.getElementById('wsBtn').click(); 1`);
  await sleep(900);
  await snap("ws");
  await ev(`document.getElementById('wsClose').click(); 1`);
  await sleep(300);

  // ---- 深色主题 ----
  await ev(`document.documentElement.setAttribute('data-theme','dark'); 1`);
  await sleep(300);
  await snap("dark");
  await ev(`document.documentElement.setAttribute('data-theme','light'); 1`);
  await sleep(200);

  // ---- 移动端视口（<=720px 的 @media） ----
  await send("Emulation.setDeviceMetricsOverride", { width: 400, height: 800, deviceScaleFactor: 1, mobile: true });
  await sleep(800);
  await snap("mobile");
  await send("Emulation.clearDeviceMetricsOverride");
  await sleep(300);

  fs.mkdirSync(path.dirname(path.resolve(OUT)), { recursive: true });
  fs.writeFileSync(OUT, JSON.stringify(result));
  const n = Object.fromEntries(Object.entries(result.states).map(([k, v]) => [k, Object.keys(v).length]));
  console.log("saved", OUT, JSON.stringify(n), "conv:", JSON.stringify(result.pickedConv));
  ws.close();
}
function packPick(s) { try { return JSON.parse(s); } catch (e) { return s; } }

main().then(() => process.exit(0)).catch((e) => { console.error(e); process.exit(1); });
