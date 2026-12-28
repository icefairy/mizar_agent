#!/usr/bin/env python3
"""比较两份 WebUI 样式快照（scripts/webui-style-snap.mjs 产物）。

用法: python3 scripts/webui-style-diff.py base.json new.json [--max 40]
退出码 0 = 无差异；1 = 有差异（逐条列出「元素路径 + 属性: 旧 -> 新」）。
元素路径按 DOM 结构序号生成（body/0:div/2:div/...），不依赖 class 名，所以换 class 也能对比。"""
import json, sys

def main():
    base = json.load(open(sys.argv[1]))
    new = json.load(open(sys.argv[2]))
    maxshow = 40
    if "--max" in sys.argv:
        maxshow = int(sys.argv[sys.argv.index("--max") + 1])
    total = 0
    for state in base["states"]:
        b = base["states"][state]
        n = new["states"].get(state)
        if n is None:
            print(f"[{state}] 缺该状态"); total += 1; continue
        only_b = sorted(set(b) - set(n))
        only_n = sorted(set(n) - set(b))
        diffs = []
        for path in sorted(set(b) & set(n)):
            rb, rn = b[path], n[path]
            for k in rb:
                if rb[k] != rn.get(k):
                    diffs.append((path, k, rb[k], rn.get(k)))
        print(f"== [{state}] 元素 {len(b)}→{len(n)} 仅base {len(only_b)} 仅new {len(only_n)} 属性diff {len(diffs)}")
        total += len(diffs) + len(only_b) + len(only_n)
        for p in only_b[:5]:
            print("   仅base:", p)
        for p in only_n[:5]:
            print("   仅new :", p)
        for (p, k, x, y) in diffs[:maxshow]:
            print(f"   {p}  {k}: {x!r} -> {y!r}")
        if len(diffs) > maxshow:
            print(f"   …还有 {len(diffs) - maxshow} 条")
    print("TOTAL DIFF:", total)
    sys.exit(1 if total else 0)

main()
