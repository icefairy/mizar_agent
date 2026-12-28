# mizar WebUI 的 Tailwind CSS（dev-time 构建）

产出：`internal/server/webui/tailwind.css`（**已入库**，随 `go:embed webui` 进二进制）。
运行时不需要 node；只有改了 `index.html` / `app.js` 里用到的 Tailwind class 时才需要重跑。

## 用法

```bash
# 首次（装 CLI，devDependency，不进二进制）
cd tools/webui-css && npm install

# 生成（也可在仓库根目录 make webui-css）
npm run build

# 边改边看
npm run watch
```

`make webui-css` 是同一件事的仓库入口。

## 设计取舍

- **不用 CDN**（`cdn.tailwindcss.com` 是浏览器里运行时编译，要联网、体积大）——mizar 常在内网/离线用。
- **不引 preflight**：preflight 会把 `h1-h6` / `ul` / `table` / `blockquote` 全重置，而
  markdown 渲染结果（`app.js` 的 `md()`）依赖 `style.css` 里 `.msg .body ...` 那几十条样式。
  这里只引 `theme` + `utilities` 两个 layer。
- **深色主题仍由 `style.css` 的 `[data-theme="dark"]` 切换**（不是 `prefers-color-scheme`），
  用 `@custom-variant dark (&:where([data-theme="dark"], [data-theme="dark"] *))` 接上，
  所以 `dark:bg-code` 这类写法能用。
- **主题色桥接**：`@theme inline` 把 `style.css` 的 CSS 变量映射成语义色，值仍是 `var(--x)`，
  改 theme 时 utilities 自动跟随：
  `bg-bg / bg-panel / bg-side / bg-hover / bg-input / bg-code / text-fg / text-dim / border-line / bg-accent / bg-accent-soft / bg-danger`。
- **扫描范围**：`index.html`（in-DOM 模板）+ `app.js`（动态 class 字符串）。

## ⚠️ 层叠顺序注意

`style.css` 是**未分层**（unlayered）样式，`tailwind.css` 的 utilities 在 `@layer utilities` 里；
按 CSS cascade layers 规则，**未分层的规则优先于分层规则**。

所以：把某组件的样式迁到 utilities 时，**必须同时删掉 `style.css` 里对应的规则**，
否则 utilities 不生效（旧规则还在压着）。目前 `tailwind.css` 与 `style.css` 是并存状态，
没有做样式迁移。

## 重构步骤（迁某个组件时）

1. 在 `index.html` 的模板里把 class 换成 utilities（例：`class="hint"` → `class="text-dim text-[11px]"`）。
2. 从 `style.css` 删掉对应规则（否则见上面的层叠顺序注意）。
3. `make webui-css` 重新生成 `tailwind.css`。
4. 浏览器里过一遍该组件的浅色/深色两套外观。

## 其它

- `node_modules/` 已在仓库根 `.gitignore` 里；`package-lock.json` 入库锁定版本。
- 生成物只有几十字节到几 KB：Tailwind 只输出模板里真正用到的 class。
