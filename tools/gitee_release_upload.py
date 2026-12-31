#!/usr/bin/env python3
"""创建 Gitee Release 并上传本地构建的 UPX 裸二进制资产（Gitee CI/CD 收费，所以本地编译后上传）。

凭据：~/.mizar/gitee-token（Gitee 私人访问令牌，40 位；也可用环境变量 GITEE_TOKEN）。
Gitee 是国内站，直连即可，不走代理。
认证方式：`Authorization: Bearer <token>`（Gitee v5 API 对个人访问令牌生效）。
注意 Gitee 建 release 必须带 body 字段，否则返回 {"messages":["body is missing"]}。

用法:
  python3 tools/gitee_release_upload.py check
  python3 tools/gitee_release_upload.py create <tag> [--title ...] [--notes-file FILE] [--asset ...]
  python3 tools/gitee_release_upload.py upload <tag> --asset FILE [--asset FILE...]
"""
import argparse
import json
import os
import sys
import urllib.parse
from pathlib import Path

try:
    import requests
except ImportError:
    sys.exit("需要 requests: pip install requests")

OWNER = "icefairy"
REPO = "mizar"
API = f"https://gitee.com/api/v5/repos/{OWNER}/{REPO}"
TOKEN_FILE = Path.home() / ".mizar" / "gitee-token"
# Gitee 只传 base 版（UPX 后裸二进制，3 平台，~28MB/个；已成 xz 的老资产不再生成）。
# 若 dist/ 里只有老 release 留下的 `<名>.xz`，会自动回退选它。
# full 版（内嵌 Zig，66~107MB）超过 Gitee 发行版附件体积限制，不传 —— 要 full 去 GitHub 下。
DEFAULT_ASSETS = [
    "mizar-linux-amd64-upx",
    "mizar-linux-arm64-upx",
    "mizar-windows-amd64.exe-upx",
]


def resolve_asset(name):
    """在 dist/ 里找资产：优先裸名，找不到回退 `<名>.xz`；都没有返回裸名（便于报错提示）。"""
    d = Path("dist")
    if (d / name).is_file():
        return str(d / name)
    if (d / (name + ".xz")).is_file():
        return str(d / (name + ".xz"))
    return str(d / name)


def load_token():
    tok = os.environ.get("GITEE_TOKEN", "").strip()
    if tok:
        return tok
    if TOKEN_FILE.is_file():
        return TOKEN_FILE.read_text(encoding="utf-8").strip()
    sys.exit(f"找不到 Gitee 访问令牌：设置 GITEE_TOKEN 或写入 {TOKEN_FILE}")


def session():
    s = requests.Session()
    s.headers.update({"Authorization": f"Bearer {load_token()}"})
    return s


def check(s):
    r = s.get(f"{API}", timeout=30)
    print("repo status", r.status_code)
    if r.ok:
        d = r.json()
        print(d.get("full_name"), d.get("html_url"))
    else:
        print(r.text[:500])
    r2 = s.get(f"{API}/releases", params={"per_page": 3}, timeout=30)
    print("releases status", r2.status_code)
    if r2.ok:
        for rel in r2.json():
            print("  ", rel.get("tag_name"), [a.get("name") for a in rel.get("assets", [])])
    return 0 if r.ok else 1


def find_release(s, tag):
    """按 tag 查 release；Gitee 的 releases 列表接口没有 tags/<tag> 子路径，只能拉列表筛。"""
    r = s.get(f"{API}/releases", params={"per_page": 50}, timeout=30)
    r.raise_for_status()
    for rel in r.json():
        if rel.get("tag_name") == tag:
            return rel
    return None


def ensure_release(s, tag, title, notes):
    rel = find_release(s, tag)
    if rel:
        print(f"Release {tag} 已存在 (id={rel['id']}), 复用")
        return rel
    # Gitee 要求 body 字段必填（缺失会 400 body is missing）
    payload = {"tag_name": tag, "name": title or tag, "body": notes or tag, "target_commitish": "main"}
    r = s.post(f"{API}/releases", json=payload, timeout=60)
    if not r.ok:
        print("创建 Release 失败:", r.status_code, r.text[:500])
        sys.exit(1)
    rel = r.json()
    print(f"Release {tag} 已创建 (id={rel['id']})")
    return rel


def upload(s, release_id, path):
    """上传一个资产。Gitee 的 attach_files 是 multipart 的 file 字段。"""
    name = path.name
    # 已存在同名资产就跳过（幂等，重跑安全）
    r = s.get(f"{API}/releases/{release_id}", timeout=30)
    if r.ok:
        for a in r.json().get("assets", []):
            if a.get("name") == name:
                print(f"  = {name} 已存在，跳过")
                return
    with path.open("rb") as f:
        r = s.post(
            f"{API}/releases/{release_id}/attach_files",
            files={"file": (name, f, "application/octet-stream")},
            timeout=(30, 1800),
        )
    if not r.ok:
        print(f"  ! {name} 上传失败: {r.status_code} {r.text[:300]}")
        sys.exit(1)
    d = r.json()
    print(f"  + {name} 上传成功 ({path.stat().st_size} bytes) -> {d.get('browser_download_url', '')}")


def cmd_create(s, tag, title, notes, assets):
    rel = ensure_release(s, tag, title, notes)
    for asset in assets:
        p = Path(asset)
        if not p.is_file():
            sys.exit(f"资产不存在: {p}")
        upload(s, rel["id"], p)
    print(f"完成: https://gitee.com/{OWNER}/{REPO}/releases/tag/{urllib.parse.quote(tag)}")
    return 0


def cmd_upload(s, tag, assets):
    rel = find_release(s, tag)
    if not rel:
        sys.exit(f"找不到 release {tag}，先跑 create")
    for asset in assets:
        p = Path(asset)
        if not p.is_file():
            sys.exit(f"资产不存在: {p}")
        upload(s, rel["id"], p)
    return 0


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("check")
    c = sub.add_parser("create")
    c.add_argument("tag")
    c.add_argument("--title")
    c.add_argument("--notes-file")
    c.add_argument("--notes", default="")
    c.add_argument("--asset", action="append", dest="assets")
    u = sub.add_parser("upload")
    u.add_argument("tag")
    u.add_argument("--asset", action="append", dest="assets", required=True)
    args = ap.parse_args()
    s = session()
    if args.cmd == "check":
        return check(s)
    if args.cmd == "create":
        notes = args.notes
        if args.notes_file:
            notes = Path(args.notes_file).read_text(encoding="utf-8")
        assets = args.assets or [resolve_asset(a) for a in DEFAULT_ASSETS]
        return cmd_create(s, args.tag, args.title, notes, assets)
    return cmd_upload(s, args.tag, args.assets)


if __name__ == "__main__":
    sys.exit(main())
