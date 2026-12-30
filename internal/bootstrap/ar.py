#!/usr/bin/env python3
"""assetroom 环境端单文件无依赖命令行工具（仅依赖 Python 3.8+ 标准库）。"""

from __future__ import annotations

import argparse
import base64
import difflib
import hashlib
import http.client
import io
import json
import os
import posixpath
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Set, Tuple

STATE_FILENAME = ".assetroom-state.json"
LOCAL_CONFIG_FILE = ".assetroom.json"
CACHE_VERSION = 1
# 由外部仓库按锁定版本生成的技能带此标签，直接修改会在下次生成时丢失
VENDOR_TAG = "vendor"
# 技能运行时在自身目录内生成的内容，不属于资产
SKILL_RUNTIME_NAMES = {"__pycache__", "node_modules", ".DS_Store"}


class AssetroomError(RuntimeError):
    def __init__(self, message: str, status: int = 0, code: str = "", payload: Optional[Dict[str, Any]] = None):
        super().__init__(message)
        self.status = status
        self.code = code
        self.payload = payload or {}


def user_config_path() -> Path:
    xdg = os.environ.get("XDG_CONFIG_HOME")
    base = Path(xdg) if xdg else (Path.home() / ".config")
    return base / "assetroom" / "env.json"


def resolve_credentials(args: argparse.Namespace) -> Tuple[str, str]:
    url = getattr(args, "url", None) or os.environ.get("ASSETROOM_URL", "")
    token = getattr(args, "token", None) or os.environ.get("ASSETROOM_TOKEN", "")
    if not url or not token:
        for candidate in (Path.cwd() / LOCAL_CONFIG_FILE, user_config_path()):
            if candidate.is_file():
                try:
                    data = json.loads(candidate.read_text(encoding="utf-8"))
                    url = url or str(data.get("url", ""))
                    token = token or str(data.get("token", ""))
                except Exception:
                    pass
            if url and token:
                break
    url = url.strip().rstrip("/")
    token = token.strip()
    if not url:
        raise AssetroomError("缺少服务地址：请设置 ASSETROOM_URL、传 --url 或先运行 ar.py login")
    if not token:
        raise AssetroomError("缺少环境授权码：请设置 ASSETROOM_TOKEN、传 --token 或先运行 ar.py login")
    return url, token


def api_request(
    base_url: str,
    token: str,
    method: str,
    path: str,
    query: Optional[Dict[str, Any]] = None,
    body: Optional[bytes] = None,
    content_type: str = "application/json",
    timeout: int = 60,
    allow_cache: bool = True,
) -> Tuple[bytes, Dict[str, str]]:
    """请求服务端；服务不可达且存在离线缓存时，GET 自动改读缓存，写入直接报错。"""
    cache = OfflineCache.open(base_url, token) if allow_cache else None
    if cache and cache.offline:
        return cache.respond(method, path, query), {}
    if cache and method == "GET":
        timeout = min(timeout, 15)
    full_url = base_url + path
    if query:
        clean_q = {k: v for k, v in query.items() if v is not None and v != ""}
        if clean_q:
            full_url += "?" + urllib.parse.urlencode(clean_q, doseq=True)
    headers = {
        "Authorization": f"Bearer {token}",
        "User-Agent": "assetroom-ar.py/1.0",
    }
    if body is not None:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(full_url, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            resp_headers = {k.lower(): v for k, v in resp.headers.items()}
            return resp.read(), resp_headers
    except urllib.error.HTTPError as exc:
        if cache and (exc.code in (502, 503, 504) or 520 <= exc.code <= 527):
            return cache.go_offline(f"HTTP {exc.code}").respond(method, path, query), {}
        raw = exc.read()
        payload: Dict[str, Any] = {}
        msg = f"HTTP {exc.code}"
        code = ""
        try:
            payload = json.loads(raw.decode("utf-8"))
            code = str(payload.get("code", ""))
            msg = str(payload.get("message", msg))
            if "current_revision" in payload:
                msg += f" (服务端当前 revision={payload['current_revision']})"
        except Exception:
            text = raw.decode("utf-8", errors="replace").strip()
            if text:
                msg = f"{msg}: {text}"
        raise AssetroomError(msg, status=exc.code, code=code, payload=payload) from None
    except (OSError, http.client.HTTPException) as exc:
        reason = getattr(exc, "reason", None) or exc or type(exc).__name__
        if cache:
            return cache.go_offline(str(reason)).respond(method, path, query), {}
        raise AssetroomError(f"连接服务端失败: {reason}", code="unreachable") from None


def parse_asset_ref(ref: str) -> Tuple[str, str]:
    parts = ref.strip().strip("/").split("/", 1)
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise AssetroomError(f"资产标识 '{ref}' 格式无效，应为 <kind>/<slug>（如 project/demo-service）")
    return parts[0].lower(), parts[1].lower()


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(p: Path) -> str:
    h = hashlib.sha256()
    with p.open("rb") as f:
        while True:
            chunk = f.read(65536)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def safe_clean_relpath(raw: str) -> str:
    norm = raw.replace("\\", "/").strip()
    while norm.startswith("./"):
        norm = norm[2:]
    if not norm or norm == "." or norm.startswith("/"):
        raise AssetroomError(f"归档包含非法路径: {raw}")
    segs = norm.split("/")
    for seg in segs:
        if seg in ("", ".", ".."):
            raise AssetroomError(f"归档包含非法路径段: {raw}")
    cleaned = posixpath.normpath(norm)
    if cleaned.startswith("../") or cleaned == ".." or cleaned.startswith("/"):
        raise AssetroomError(f"归档路径越界: {raw}")
    return cleaned


def read_tar_gz_safely(archive_bytes: bytes) -> Dict[str, Tuple[bytes, int]]:
    """返回 {相对路径: (内容, 权限位)}，拒绝符号链接与越界路径。"""
    out: Dict[str, Tuple[bytes, int]] = {}
    with tarfile.open(fileobj=io.BytesIO(archive_bytes), mode="r:gz") as tf:
        for member in tf.getmembers():
            if member.isdir():
                continue
            if not member.isfile():
                raise AssetroomError(f"拒绝解包非常规文件或符号链接: {member.name}")
            rel = safe_clean_relpath(member.name)
            if rel == STATE_FILENAME or rel.endswith("/" + STATE_FILENAME):
                continue
            fobj = tf.extractfile(member)
            out[rel] = (fobj.read() if fobj is not None else b"", member.mode & 0o777)
    return out


def resolve_inside(root: Path, rel: str) -> Path:
    """定位目录内的文件，拒绝经由路径段或已有符号链接越出目录。"""
    root_resolved = root.resolve()
    out_path = (root / safe_clean_relpath(rel)).resolve()
    if root_resolved not in out_path.parents:
        raise AssetroomError(f"拒绝越界写入路径: {rel}")
    return out_path


def extract_tar_gz_safely(archive_bytes: bytes, dest_dir: Path) -> Dict[str, str]:
    dest_dir.mkdir(parents=True, exist_ok=True)
    file_hashes: Dict[str, str] = {}
    for rel, (data, mode) in read_tar_gz_safely(archive_bytes).items():
        out_path = resolve_inside(dest_dir, rel)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_bytes(data)
        if os.name != "nt" and mode:
            os.chmod(out_path, mode)
        file_hashes[rel] = sha256_bytes(data)
    return file_hashes


def scan_local_tree(root: Path, kind: str = "") -> Dict[str, Path]:
    files: Dict[str, Path] = {}
    for p in sorted(root.rglob("*")):
        if kind == "skill" and SKILL_RUNTIME_NAMES.intersection(p.relative_to(root).parts):
            continue
        if p.is_symlink():
            raise AssetroomError(f"拒绝打包符号链接: {p}")
        if not p.is_file():
            continue
        rel = p.relative_to(root).as_posix()
        if rel == STATE_FILENAME or rel.endswith("/" + STATE_FILENAME):
            continue
        segs = rel.split("/")
        if kind == "deploy" and any(s in (".git", "source") for s in segs):
            raise AssetroomError(f"deploy 部署包禁止包含 .git 或 source 子目录: {rel}")
        files[rel] = p
    return files


def pack_dir_tar_gz(root: Path, kind: str = "") -> Tuple[bytes, Dict[str, str]]:
    files = scan_local_tree(root, kind=kind)
    if not files:
        raise AssetroomError(f"目录 {root} 内没有任何可上传的文件")
    hashes: Dict[str, str] = {}
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        for rel, full_path in sorted(files.items()):
            data = full_path.read_bytes()
            hashes[rel] = sha256_bytes(data)
            info = tarfile.TarInfo(name=rel)
            info.size = len(data)
            st_mode = full_path.stat().st_mode
            if st_mode & stat.S_IXUSR:
                info.mode = 0o755
            else:
                info.mode = 0o644
            info.mtime = int(full_path.stat().st_mtime)
            tf.addfile(info, io.BytesIO(data))
    return buf.getvalue(), hashes


def pack_single_file_tar_gz(file_path: Path) -> Tuple[bytes, Dict[str, str]]:
    if not file_path.is_file() or file_path.is_symlink():
        raise AssetroomError(f"{file_path} 不是有效的普通文件")
    data = file_path.read_bytes()
    rel = file_path.name
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        info = tarfile.TarInfo(name=rel)
        info.size = len(data)
        info.mode = 0o755 if (file_path.stat().st_mode & stat.S_IXUSR) else 0o644
        info.mtime = int(file_path.stat().st_mtime)
        tf.addfile(info, io.BytesIO(data))
    return buf.getvalue(), {rel: sha256_bytes(data)}


def write_utf8_lf(path: Path, text: str) -> None:
    normalized = text.replace("\r\n", "\n").replace("\r", "\n")
    path.write_bytes(normalized.encode("utf-8"))


def write_private_json(path: Path, data: Any) -> None:
    text = json.dumps(data, ensure_ascii=False, indent=2) + "\n"
    write_atomic(path, text.encode("utf-8"))


def write_atomic(path: Path, data: bytes, mode: int = 0o600) -> None:
    """写入同目录临时文件后替换，中断时保留旧内容。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".ar-", dir=str(path.parent))
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        if os.name != "nt":
            os.chmod(tmp, mode)
        os.replace(tmp, path)
    except BaseException:
        if os.path.exists(tmp):
            os.unlink(tmp)
        raise


def load_json_file(path: Path) -> Optional[Dict[str, Any]]:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


# ============================================================================
# Offline cache
# ============================================================================


def cache_root(home: Optional[Path] = None) -> Path:
    if home is not None:
        return home / ".cache" / "assetroom"
    custom = os.environ.get("ASSETROOM_CACHE_DIR")
    if custom:
        return Path(custom).expanduser()
    xdg = os.environ.get("XDG_CACHE_HOME")
    return (Path(xdg) if xdg else Path.home() / ".cache") / "assetroom"


class OfflineCache:
    """某个环境最近一次 sync 的完整快照：index.json 保存资产元数据，blobs/ 按 SHA-256 保存文件。"""

    _opened: Dict[Tuple[str, str], Optional["OfflineCache"]] = {}

    def __init__(self, root: Path, index: Dict[str, Any]):
        self.root = root
        self.index = index
        self.offline = False

    @staticmethod
    def dir_for(url: str, token: str, home: Optional[Path] = None) -> Path:
        return cache_root(home) / sha256_bytes(f"{url}\n{token}".encode("utf-8"))[:16]

    @classmethod
    def load(cls, root: Path) -> Optional["OfflineCache"]:
        index = load_json_file(root / "index.json")
        if not index or index.get("version") != CACHE_VERSION:
            return None
        return cls(root, index)

    @classmethod
    def open(cls, url: str, token: str) -> Optional["OfflineCache"]:
        key = (url, token)
        if key not in cls._opened:
            cls._opened[key] = cls.load(cls.dir_for(url, token))
        return cls._opened[key]

    def go_offline(self, reason: str) -> "OfflineCache":
        if not self.offline:
            self.offline = True
            at = time.strftime("%Y-%m-%d %H:%M", time.localtime(int(self.index["synced_at"]) / 1000))
            sys.stderr.write(f"提示: 服务不可达（{reason}），以下内容来自 {at} 的离线缓存，仅可读取。\n")
        return self

    def blob_path(self, sha: str) -> Path:
        return self.root / "blobs" / sha

    def read_blob(self, sha: str) -> bytes:
        try:
            return self.blob_path(sha).read_bytes()
        except OSError:
            raise AssetroomError(f"离线缓存缺少文件 {sha[:12]}，请联网后重新执行 ar.py sync") from None

    def respond(self, method: str, path: str, query: Optional[Dict[str, Any]]) -> bytes:
        """按服务端同名读取接口的格式返回缓存内容。"""
        q = {
            k: ",".join(map(str, v)) if isinstance(v, (list, tuple)) else str(v)
            for k, v in (query or {}).items() if v not in (None, "")
        }
        if method != "GET":
            raise AssetroomError("服务不可达，离线时不能写入，请联网后重试", code="offline_read_only")
        ov = self.index["overview"]

        def dump(obj: Any) -> bytes:
            return json.dumps(obj, ensure_ascii=False).encode("utf-8")

        if path == "/api/v1/whoami":
            return dump({k: ov.get(k) for k in ("environment", "limits")})
        if path == "/api/v1/overview":
            if q.get("format") != "md":
                return dump(ov)
            return str(self.index["texts"]["overview_full" if q.get("full") else "overview"]).encode("utf-8")
        if path in ("/api/v1/export/hosts.yaml", "/api/v1/export/projects.yaml"):
            return str(self.index["texts"][path.rsplit("/", 1)[1]]).encode("utf-8")
        if path == "/api/v1/assets":
            if q.get("archived"):
                raise AssetroomError("离线缓存不含归档项目，请联网后查看", code="offline_read_only")
            kinds = {k.strip().lower() for k in q.get("kind", "").split(",") if k.strip()}
            tags = {t.strip().lower() for t in q.get("tag", "").split(",") if t.strip()}
            word = q.get("q", "").strip().lower()
            items = [
                a for a in ov["assets"]
                if (not kinds or a["kind"] in kinds)
                and tags.issubset(a.get("tags") or [])
                and (not word or any(
                    word in str(v).lower() for v in (a["slug"], a["title"], a.get("summary"), a.get("tags"))
                ))
            ]
            return dump({"total": len(items), "assets": items})

        segs = path.split("/", 6)  # ["", "api", "v1", "assets", kind, slug, rest]
        rest = urllib.parse.unquote(segs[6]) if len(segs) > 6 else ""
        asset = self.index["assets"].get("/".join(segs[4:6])) if len(segs) > 5 else None
        if asset is None:
            raise AssetroomError("离线缓存中没有该资产，或当前环境未获授权", status=404, code="not_found")
        if rest.startswith("revisions") or q.get("rev") not in (None, str(asset["revision"])):
            raise AssetroomError("离线缓存只保存最新版本，读取历史版本需要联网", code="offline_read_only")
        if not rest:
            return dump(asset)
        if rest.startswith("raw/"):
            for f in asset["files"]:
                if f["path"] == rest[4:]:
                    return self.read_blob(f["sha256"])
            raise AssetroomError("资产中没有该文件", status=404, code="not_found")
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as tf:
            for f in asset["files"]:
                data = self.read_blob(f["sha256"])
                info = tarfile.TarInfo(name=f["path"])
                info.size, info.mode = len(data), int(f.get("mode") or 0o644)
                tf.addfile(info, io.BytesIO(data))
        return buf.getvalue()


# ============================================================================
# CLI Subcommands
# ============================================================================


def cmd_login(args: argparse.Namespace) -> int:
    url = (args.url or os.environ.get("ASSETROOM_URL", "")).strip().rstrip("/")
    token = (args.token or os.environ.get("ASSETROOM_TOKEN", "")).strip()
    if not url or not token:
        raise AssetroomError("login 需要同时提供 --url 与 --token")
    raw, _ = api_request(url, token, "GET", "/api/v1/whoami", allow_cache=False)
    info = json.loads(raw.decode("utf-8"))
    target = (Path.cwd() / LOCAL_CONFIG_FILE) if args.local else user_config_path()
    write_private_json(target, {"url": url, "token": token})
    env = info.get("environment", {})
    print(f"已保存配置至 {target}")
    print(f"环境: {env.get('name')} | 权限: {env.get('permission')} | 模板: {env.get('template_name')}")
    return 0


def cmd_whoami(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    raw, _ = api_request(url, token, "GET", "/api/v1/whoami")
    if args.json:
        sys.stdout.write(raw.decode("utf-8"))
        return 0
    data = json.loads(raw.decode("utf-8"))
    env = data.get("environment", {})
    limits = data.get("limits", {})
    print(f"环境名称: {env.get('name')} ({env.get('id')})")
    print(f"授权模板: {env.get('template_name')} ({env.get('template_slug')})")
    print(f"读写权限: {env.get('permission')}")
    if env.get("scoped_projects"):
        print(f"关联项目: {', '.join(env['scoped_projects'])}")
    print(f"单文件上限: {limits.get('max_file_bytes')} 字节")
    return 0


def cmd_overview(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    fmt = "json" if args.json else "md"
    query: Dict[str, Any] = {"format": fmt}
    if getattr(args, "full", False):
        query["full"] = "1"
    raw, _ = api_request(url, token, "GET", "/api/v1/overview", query=query)
    sys.stdout.write(raw.decode("utf-8"))
    if not raw.endswith(b"\n"):
        sys.stdout.write("\n")
    return 0


def format_day(ms: Any) -> str:
    return time.strftime("%Y-%m-%d", time.localtime(int(ms) / 1000))


def cmd_list(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    q: Dict[str, Any] = {}
    if args.kind:
        q["kind"] = args.kind
    if args.tag:
        q["tag"] = args.tag
    if args.q:
        q["q"] = args.q
    if args.archived:
        q["archived"] = "1"
    raw, _ = api_request(url, token, "GET", "/api/v1/assets", query=q)
    if args.json:
        sys.stdout.write(raw.decode("utf-8"))
        return 0
    data = json.loads(raw.decode("utf-8"))
    assets = data.get("assets", [])
    if not assets:
        print("（当前筛选条件下无可见资产）")
        return 0
    for item in assets:
        tags = ",".join(item.get("tags") or [])
        tag_str = f" [{tags}]" if tags else ""
        summary = f" - {item['summary']}" if item.get("summary") else ""
        archived = f" [归档于 {format_day(item['archived_at'])}]" if item.get("archived_at") else ""
        print(f"{item['kind']}/{item['slug']} (rev {item['revision']}) {item['title']}{archived}{tag_str}{summary}")
    return 0


def cmd_export(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    endpoint = "/api/v1/export/hosts.yaml" if args.target == "hosts" else "/api/v1/export/projects.yaml"
    raw, _ = api_request(url, token, "GET", endpoint)
    if args.output:
        Path(args.output).write_bytes(raw)
        print(f"已导出至 {args.output}")
    else:
        sys.stdout.write(raw.decode("utf-8"))
    return 0


def sh_quote(val: str) -> str:
    return "'" + val.replace("'", "'\"'\"'") + "'"


def cmd_get(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    kind, slug = parse_asset_ref(args.asset)
    if args.raw:
        rel = args.raw.lstrip("/")
        q = {"rev": args.rev} if args.rev else None
        raw, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}/raw/{rel}", query=q)
        if args.output:
            Path(args.output).write_bytes(raw)
        else:
            sys.stdout.buffer.write(raw)
        return 0

    path = f"/api/v1/assets/{kind}/{slug}"
    if args.rev:
        path = f"/api/v1/assets/{kind}/{slug}/revisions/{args.rev}"
    raw, _ = api_request(url, token, "GET", path)
    asset = json.loads(raw.decode("utf-8"))

    if args.env_export:
        if kind != "credential":
            raise AssetroomError("--env-export 仅适用于 credential 类型资产")
        spec = asset.get("spec") or {}
        env_map = dict(spec.get("env") or {})
        if spec.get("token"):
            var_name = spec.get("env_var") or ("ASSETROOM_CRED_" + slug.upper().replace("-", "_").replace(".", "_"))
            env_map.setdefault(var_name, str(spec["token"]))
        for k, v in sorted(env_map.items()):
            print(f"export {k}={sh_quote(str(v))}")
        return 0

    print(json.dumps(asset, ensure_ascii=False, indent=2))
    return 0


def cmd_set(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    kind, slug = parse_asset_ref(args.asset)

    existing: Optional[Dict[str, Any]] = None
    try:
        raw_cur, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}")
        existing = json.loads(raw_cur.decode("utf-8"))
    except AssetroomError as exc:
        if exc.status != 404:
            raise

    base_rev = args.base_rev if args.base_rev is not None else (int(existing["revision"]) if existing else 0)

    spec_obj: Dict[str, Any] = dict((existing or {}).get("spec") or {})
    if args.spec_json:
        spec_obj = json.loads(args.spec_json)
    elif args.spec_file:
        content = sys.stdin.read() if args.spec_file == "-" else Path(args.spec_file).read_text(encoding="utf-8")
        spec_obj = json.loads(content)

    tags: List[str]
    if args.tags is not None:
        tags = [t.strip() for t in args.tags.split(",") if t.strip()]
    elif existing:
        tags = list(existing.get("tags") or [])
    else:
        tags = []

    title = args.title if args.title is not None else ((existing or {}).get("title") or slug)
    payload: Dict[str, Any] = {
        "base_revision": base_rev,
        "title": title,
        "tags": tags,
        "spec": spec_obj,
        "change_note": args.message or "",
    }
    if args.summary is not None:
        payload["summary"] = args.summary
    elif existing and "summary" in existing:
        payload["summary"] = existing["summary"]

    body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    resp_raw, _ = api_request(url, token, "POST", f"/api/v1/assets/{kind}/{slug}", body=body)
    updated = json.loads(resp_raw.decode("utf-8"))
    print(f"已保存 {kind}/{slug} -> revision {updated.get('revision')}")
    return 0


def put_project_spec(url: str, token: str, asset: Dict[str, Any], spec: Dict[str, Any], note: str) -> int:
    """只替换项目 spec，标题、摘要与标签保持原样，返回新版本号。"""
    body = json.dumps({
        "base_revision": asset["revision"],
        "title": asset["title"],
        "summary": asset.get("summary", ""),
        "tags": asset.get("tags") or [],
        "spec": spec,
        "change_note": note,
    }, ensure_ascii=False).encode("utf-8")
    raw, _ = api_request(url, token, "POST", f"/api/v1/assets/project/{asset['slug']}", body=body)
    return int(json.loads(raw.decode("utf-8"))["revision"])


def load_project(url: str, token: str, ref: str) -> Dict[str, Any]:
    kind, slug = parse_asset_ref(ref if "/" in ref else f"project/{ref}")
    if kind != "project":
        raise AssetroomError("只有项目可以归档，其他资产不再使用时请删除")
    raw, _ = api_request(url, token, "GET", f"/api/v1/assets/project/{slug}")
    return json.loads(raw.decode("utf-8"))


def cmd_archive(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    asset = load_project(url, token, args.project)
    spec = dict(asset.get("spec") or {})
    old = spec.get("archive") or {}
    if args.date:
        try:
            at = int(time.mktime(time.strptime(args.date, "%Y-%m-%d")) * 1000)
        except ValueError:
            raise AssetroomError("--date 格式应为 YYYY-MM-DD") from None
    else:
        at = int(old.get("archived_at") or time.time() * 1000)
    archive = dict(old, archived_at=at, reason=args.reason)
    for key in ("location", "restore"):
        if getattr(args, key) is not None:
            archive[key] = getattr(args, key)
    spec["archive"] = archive
    rev = put_project_spec(url, token, asset, spec, args.message or f"归档：{args.reason}")
    print(f"已归档 project/{asset['slug']} -> revision {rev}；默认清单与同步不再包含它，用 ar.py list --archived 查看")
    return 0


def cmd_unarchive(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    asset = load_project(url, token, args.project)
    spec = dict(asset.get("spec") or {})
    if spec.pop("archive", None) is None:
        raise AssetroomError(f"project/{asset['slug']} 没有归档")
    rev = put_project_spec(url, token, asset, spec, args.message or "恢复为在用")
    print(f"已恢复 project/{asset['slug']} -> revision {rev}")
    return 0


def cmd_delete(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    kind, slug = parse_asset_ref(args.asset)
    base_rev = args.base_rev
    if base_rev is None:
        raw_cur, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}")
        base_rev = int(json.loads(raw_cur.decode("utf-8"))["revision"])
    body = json.dumps({"base_revision": base_rev, "change_note": args.message or ""}).encode("utf-8")
    api_request(url, token, "POST", f"/api/v1/assets/{kind}/{slug}/delete", body=body)
    print(f"已删除 {kind}/{slug}（基于 revision {base_rev}）")
    return 0


def cmd_pull(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    kind, slug = parse_asset_ref(args.asset)
    meta_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}")
    meta = json.loads(meta_raw.decode("utf-8"))
    rev = int(meta["revision"])
    files = meta.get("files") or []
    if not files:
        target_file = Path(args.output or f"{slug}.json")
        write_private_json(target_file, meta)
        print(f"已拉取元数据 {kind}/{slug} (rev {rev}) -> {target_file}")
        return 0

    arch_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}/archive.tar.gz")
    dest_dir = Path(args.output or f"./{slug}")
    file_hashes = extract_tar_gz_safely(arch_raw, dest_dir)
    state = {
        "kind": kind,
        "slug": slug,
        "base_revision": rev,
        "title": meta.get("title", slug),
        "tags": meta.get("tags", []),
        "files": file_hashes,
    }
    write_private_json(dest_dir / STATE_FILENAME, state)
    print(f"已拉取 {kind}/{slug} (rev {rev}, {len(file_hashes)} 个文件) -> {dest_dir}")
    return 0


def compute_local_dir_diff(target_dir: Path) -> Tuple[Dict[str, Any], Dict[str, Path], List[str], List[str], List[str]]:
    state_file = target_dir / STATE_FILENAME
    if not state_file.is_file():
        raise AssetroomError(f"{target_dir} 下未找到 {STATE_FILENAME}，请先通过 ar.py pull 拉取")
    state = json.loads(state_file.read_text(encoding="utf-8"))
    kind = str(state.get("kind", ""))
    base_files: Dict[str, str] = dict(state.get("files") or {})

    cur_paths = scan_local_tree(target_dir, kind=kind)
    cur_hashes = {rel: sha256_file(p) for rel, p in cur_paths.items()}

    added = sorted(k for k in cur_hashes if k not in base_files)
    removed = sorted(k for k in base_files if k not in cur_hashes)
    modified = sorted(k for k in cur_hashes if k in base_files and cur_hashes[k] != base_files[k])
    return state, cur_paths, added, modified, removed


def cmd_diff(args: argparse.Namespace) -> int:
    target_dir = Path(args.dir)
    state, cur_paths, added, modified, removed = compute_local_dir_diff(target_dir)
    kind = str(state.get("kind", ""))
    slug = str(state.get("slug", ""))
    base_rev = int(state.get("base_revision", 0))

    print(f"本地目录: {target_dir} ({kind}/{slug}, base_revision={base_rev})")
    if not added and not removed and not modified:
        print("本地无修改。")
    else:
        for k in added:
            print(f"  + 新增: {k}")
        for k in modified:
            print(f"  ~ 修改: {k}")
        for k in removed:
            print(f"  - 删除: {k}")

    if args.remote:
        url, token = resolve_credentials(args)
        raw, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}")
        remote_meta = json.loads(raw.decode("utf-8"))
        remote_rev = int(remote_meta["revision"])
        print(f"服务端最新版本: revision={remote_rev}" + (" (与本地基线一致)" if remote_rev == base_rev else " (服务端已有新提交！)"))
        for rel in modified:
            r_bytes, _ = api_request(url, token, "GET", f"/api/v1/assets/{kind}/{slug}/raw/{rel}")
            l_bytes = cur_paths[rel].read_bytes()
            try:
                r_lines = r_bytes.decode("utf-8").splitlines(keepends=True)
                l_lines = l_bytes.decode("utf-8").splitlines(keepends=True)
                diff = difflib.unified_diff(r_lines, l_lines, fromfile=f"remote/{rel}", tofile=f"local/{rel}")
                sys.stdout.writelines(diff)
            except UnicodeDecodeError:
                print(f"  （二进制文件差异: {rel}）")
    return 0


def prepare_skill_push(url: str, token: str, slug: str, root: Path, base_rev: int, vendor: bool) -> None:
    """推送技能前的检查：修改会立即影响所有环境。文本文件就地统一为 LF 换行符。"""
    if base_rev and not vendor:
        meta = json.loads(api_request(url, token, "GET", f"/api/v1/assets/skill/{slug}")[0].decode("utf-8"))
        if VENDOR_TAG in (meta.get("tags") or []):
            raise AssetroomError(
                f"skill/{slug} 是第三方技能，由技能仓库按锁定版本生成，直接修改会丢失；"
                "请在该仓库添加补丁，或另存为新的技能标识"
            )
    files = scan_local_tree(root, kind="skill")
    if "SKILL.md" not in files:
        raise AssetroomError(f"{root} 缺少 SKILL.md，未推送")
    head = files["SKILL.md"].read_text(encoding="utf-8").replace("\r\n", "\n")
    if not head.startswith("---\n") or "\n---" not in head[4:]:
        raise AssetroomError("SKILL.md 缺少开头的 YAML 元数据（name、description），未推送")
    fields = {ln.split(":", 1)[0].strip() for ln in head[4:].split("\n---", 1)[0].splitlines() if ":" in ln}
    if not {"name", "description"} <= fields:
        raise AssetroomError("SKILL.md 元数据必须包含 name 与 description，未推送")
    for path in files.values():
        data = path.read_bytes()
        if b"\r\n" in data and b"\0" not in data and path.suffix.lower() not in (".bat", ".cmd"):
            path.write_bytes(data.replace(b"\r\n", b"\n"))


def cmd_push(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    if args.second_path is not None:
        ref_str = args.first
        target_path = Path(args.second_path)
    else:
        ref_str = ""
        target_path = Path(args.first)

    state: Dict[str, Any] = {}
    state_path = (target_path / STATE_FILENAME) if target_path.is_dir() else None
    if state_path and state_path.is_file():
        state = json.loads(state_path.read_text(encoding="utf-8"))

    if ref_str:
        kind, slug = parse_asset_ref(ref_str)
    elif state.get("kind") and state.get("slug"):
        kind, slug = str(state["kind"]), str(state["slug"])
    else:
        raise AssetroomError("未找到本地 .assetroom-state.json，请显式指定 <kind>/<slug> <path>")

    if args.base_rev is not None:
        base_rev = args.base_rev
    elif "base_revision" in state:
        base_rev = int(state["base_revision"])
    else:
        base_rev = 0

    if target_path.is_dir():
        if kind == "skill":
            prepare_skill_push(url, token, slug, target_path, base_rev, args.vendor)
        archive_bytes, hashes = pack_dir_tar_gz(target_path, kind=kind)
    elif target_path.is_file():
        if kind not in ("file", "credential", "deploy", "skill"):
            raise AssetroomError(f"{kind} 类型不支持直接推送单文件归档，请使用 ar.py set")
        archive_bytes, hashes = pack_single_file_tar_gz(target_path)
    else:
        raise AssetroomError(f"路径不存在: {target_path}")

    query: Dict[str, Any] = {
        "base_revision": base_rev,
        "note": args.message or "",
    }
    if args.title:
        query["title"] = args.title
    elif base_rev == 0:
        query["title"] = state.get("title") or slug
    if args.summary is not None:
        query["summary"] = args.summary
    if args.tags is not None:
        query["tags"] = args.tags
    elif base_rev == 0 and state.get("tags"):
        query["tags"] = ",".join(state["tags"])

    resp_raw, _ = api_request(
        url,
        token,
        "POST",
        f"/api/v1/assets/{kind}/{slug}/archive.tar.gz",
        query=query,
        body=archive_bytes,
        content_type="application/gzip",
    )
    updated = json.loads(resp_raw.decode("utf-8"))
    new_rev = int(updated["revision"])
    if state_path is not None:
        write_private_json(
            state_path,
            {
                "kind": kind,
                "slug": slug,
                "base_revision": new_rev,
                "title": updated.get("title", slug),
                "tags": updated.get("tags", []),
                "files": hashes,
            },
        )
    print(f"已推送 {kind}/{slug} -> revision {new_rev} ({len(hashes)} 个文件)")
    return 0


def resolve_skill_target_dir(slug: str, target: str, use_global: bool) -> Path:
    t = target.strip()
    low = t.lower()
    home = Path.home()
    if low == "claude":
        return (home / ".claude" / "skills" / slug) if use_global else (Path.cwd() / ".claude" / "skills" / slug)
    if low == "codex":
        return (home / ".codex" / "skills" / slug) if use_global else (Path.cwd() / ".agents" / "skills" / slug)
    if low in ("agy", "antigravity"):
        return (home / ".gemini" / "config" / "skills" / slug) if use_global else (Path.cwd() / ".agent" / "skills" / slug)
    custom = Path(t)
    if custom.name.lower() == slug.lower():
        return custom
    return custom / slug


def cmd_skill_install(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    slug = args.slug.strip().lower()
    if "/" in slug:
        k, slug = parse_asset_ref(slug)
        if k != "skill":
            raise AssetroomError("skill install 只接受 skill 类型资产")
    dest = resolve_skill_target_dir(slug, args.target, args.use_global)
    meta_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/skill/{slug}")
    meta = json.loads(meta_raw.decode("utf-8"))
    arch_raw, _ = api_request(
        url, token, "GET", f"/api/v1/assets/skill/{slug}/archive.tar.gz", query={"rev": meta["revision"]}
    )
    blobs = {sha256_bytes(data): data for data, _ in read_tar_gz_safely(arch_raw).values()}
    result, detail = install_skill_tree(dest, meta, blobs.__getitem__, force=args.force)
    if result == "unmanaged":
        raise AssetroomError(f"{dest} 已存在且不是由 ar.py 安装，未改动；确认覆盖请加 --force")
    if result == "modified":
        raise AssetroomError(
            f"{dest} 有未推送的本地修改（{', '.join(detail)}），未改动；用 ar.py push 写回，或加 --force 放弃"
        )
    print(f"已安装 skill/{slug} (rev {meta['revision']}) -> {dest}")
    return 0


# ============================================================================
# Sync: 离线缓存 + 全局技能与指令安装
# ============================================================================


def install_skill_tree(
    dest: Path, asset: Dict[str, Any], read_blob: Callable[[str], bytes], force: bool = False
) -> Tuple[str, List[str]]:
    """逐文件安装技能，保留目录内的运行时产物与未受管文件。

    返回 (结果, 涉及文件)，结果为 installed / unchanged / unmanaged / modified；后两者不改动任何文件。
    """
    want = {f["path"]: f for f in asset["files"]}
    state = load_json_file(dest / STATE_FILENAME)
    managed = bool(state) and (state.get("kind"), state.get("slug")) == ("skill", asset["slug"])
    base: Dict[str, str] = dict(state.get("files") or {}) if managed and state else {}
    # 上次安装中断时，磁盘上可能已是当时的新内容
    pending: Dict[str, str] = dict(state.get("pending_files") or {}) if managed and state else {}

    if dest.is_symlink() or (dest.exists() and not dest.is_dir()):
        return "unmanaged", []
    cur: Dict[str, str] = {}
    if dest.is_dir():
        if not managed and not force and any(dest.iterdir()):
            return "unmanaged", []
        for rel in set(base) | set(want) | set(pending):
            p = resolve_inside(dest, rel)
            if p.is_file():
                cur[rel] = sha256_file(p)
        if not force:
            dirty = sorted(
                rel for rel in set(base) | (set(want) & set(cur))
                if cur.get(rel) not in (base.get(rel), pending.get(rel), (want.get(rel) or {}).get("sha256"))
            )
            if dirty:
                return "modified", dirty

    changed = [rel for rel, f in want.items() if cur.get(rel) != f["sha256"]]
    stale = [rel for rel in set(base) | set(pending) if rel not in want and rel in cur]
    new_files = {rel: f["sha256"] for rel, f in want.items()}
    new_state = {
        "kind": "skill",
        "slug": asset["slug"],
        "base_revision": int(asset["revision"]),
        "title": asset.get("title", asset["slug"]),
        "tags": asset.get("tags", []),
        "files": new_files,
    }
    if not changed and not stale and state == new_state:
        return "unchanged", []

    contents = {rel: read_blob(want[rel]["sha256"]) for rel in changed}
    dest.mkdir(parents=True, exist_ok=True)
    if changed or stale:
        partial = dict(new_state, files=base, pending_files=new_files, base_revision=int((state or {}).get("base_revision") or 0))
        write_private_json(dest / STATE_FILENAME, partial)
    for rel, data in contents.items():
        write_atomic(resolve_inside(dest, rel), data, int(want[rel].get("mode") or 0o644))
    for rel in stale:
        remove_managed_file(dest, rel)
    write_private_json(dest / STATE_FILENAME, new_state)
    return "installed", sorted(changed + stale)


def remove_managed_file(root: Path, rel: str) -> None:
    p = resolve_inside(root, rel)
    if p.is_file():
        p.unlink()
    parent = p.parent
    while parent != root.resolve() and not any(parent.iterdir()):
        parent.rmdir()
        parent = parent.parent


def uninstall_skill_tree(dest: Path, force: bool = False) -> bool:
    """移除受管技能；有本地修改或其他文件时保留。返回是否已不再受管。"""
    state = load_json_file(dest / STATE_FILENAME)
    if not state or dest.is_symlink():
        return True
    known = dict(state.get("pending_files") or {}, **(state.get("files") or {}))
    if not force:
        try:
            local = scan_local_tree(dest, kind="skill")
        except AssetroomError:  # 含符号链接等无法判断归属的内容
            return False
        pending = state.get("pending_files") or {}
        if any(sha256_file(p) not in (known.get(rel), pending.get(rel)) for rel, p in local.items()):
            return False
    shutil.rmtree(dest)
    return True


def install_node_deps(dest: Path, files_changed: bool) -> Optional[str]:
    """技能带 package-lock.json 时安装锁定依赖。返回失败说明。"""
    if not (dest / "package-lock.json").is_file() or ((dest / "node_modules").is_dir() and not files_changed):
        return None
    npm = shutil.which("npm")
    if not npm:
        return f"{dest} 需要 Node 依赖，但本机没有 npm"
    try:
        proc = subprocess.run(
            [npm, "ci", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund"],
            cwd=str(dest), stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=300,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        return f"{dest} 安装 Node 依赖失败: {exc}"
    if proc.returncode:
        lines = proc.stderr.decode("utf-8", errors="replace").strip().splitlines()
        return f"{dest} 安装 Node 依赖失败: {lines[-1] if lines else proc.returncode}"
    return None


def agent_targets(home: Optional[Path]) -> Dict[str, Tuple[Path, Path]]:
    """各 Agent 的 (全局指令文件, 全局技能目录)。"""
    base = home or Path.home()
    env = os.environ if home is None else {}
    claude = Path(env.get("CLAUDE_CONFIG_DIR") or base / ".claude")
    codex = Path(env.get("CODEX_HOME") or base / ".codex")
    return {
        "claude": (claude / "CLAUDE.md", claude / "skills"),
        "codex": (codex / "AGENTS.md", base / ".agents" / "skills"),
        "agy": (base / ".gemini" / "GEMINI.md", base / ".gemini" / "config" / "skills"),
    }


def select_agents(raw: Optional[str], targets: Dict[str, Tuple[Path, Path]]) -> List[str]:
    if raw is None:
        return [name for name, (instructions, _) in targets.items() if instructions.parent.is_dir()]
    names = [n.strip().lower() for n in raw.split(",") if n.strip() and n.strip().lower() != "none"]
    unknown = [n for n in names if n not in targets]
    if unknown:
        raise AssetroomError(f"不支持的 Agent: {', '.join(unknown)}，可选 {', '.join(targets)}、none")
    return names


def parse_duration(raw: str) -> int:
    units = {"s": 1, "m": 60, "h": 3600, "d": 86400}
    text = raw.strip().lower()
    num, unit = (text[:-1], text[-1:]) if text[-1:] in units else (text, "s")
    if not num.isdigit():
        raise AssetroomError(f"时长格式无效: {raw}，应为 30m、1h、1d 等")
    return int(num) * units[unit]


def build_snapshot(url: str, token: str, root: Path, prev: Optional[OfflineCache], timeout: int) -> Tuple[OfflineCache, int]:
    """拉取可见资产的最新快照，只下载版本有变化的资产。返回 (快照, 更新的资产数)。"""

    def get(path: str, query: Optional[Dict[str, Any]] = None) -> bytes:
        return api_request(url, token, "GET", path, query=query, timeout=timeout, allow_cache=False)[0]

    overview = json.loads(get("/api/v1/overview", {"format": "json"}).decode("utf-8"))
    listed = overview.get("assets")
    if not isinstance(listed, list):
        raise AssetroomError("服务端返回的资产清单不完整，未更新本地内容")
    old: Dict[str, Any] = dict(prev.index["assets"]) if prev else {}
    blob_dir = root / "blobs"

    def fetch(item: Dict[str, Any]) -> Tuple[str, Optional[Dict[str, Any]], bool]:
        key = f"{item['kind']}/{item['slug']}"
        asset, changed = old.get(key), False
        for _ in range(3):
            if asset is None or changed or (asset["revision"], asset["tags"]) != (item["revision"], item["tags"]):
                try:
                    asset = json.loads(get(f"/api/v1/assets/{key}").decode("utf-8"))
                except AssetroomError as exc:
                    if exc.status == 404:  # 清单返回后被删除或收回授权
                        return key, None, True
                    raise
                changed = True
                item = dict(item, revision=asset["revision"], tags=asset["tags"])
            missing = {f["sha256"] for f in asset["files"] if not (blob_dir / f["sha256"]).is_file()}
            if missing:
                archive = get(f"/api/v1/assets/{key}/archive.tar.gz", {"rev": asset["revision"]})
                for data, _mode in read_tar_gz_safely(archive).values():
                    sha = sha256_bytes(data)
                    if sha in missing:
                        write_atomic(blob_dir / sha, data)
                        missing.discard(sha)
            if not missing:
                return key, asset, changed
            changed = True
        raise AssetroomError(f"{key} 的文件与清单不一致，未更新本地内容，请稍后重试")

    with ThreadPoolExecutor(max_workers=8) as pool:
        results = list(pool.map(fetch, listed))
    assets = {key: asset for key, asset, _ in results if asset is not None}
    updated = sum(1 for _, asset, changed in results if changed and asset is not None)
    overview["assets"] = [
        dict(item, revision=assets[key]["revision"])
        for item, (key, asset, _) in zip(listed, results) if asset is not None
    ]
    if prev and not any(changed for _, _, changed in results) and prev.index["overview"] == overview:
        texts = prev.index["texts"]
    else:
        texts = {
            "overview": get("/api/v1/overview", {"format": "md"}).decode("utf-8"),
            "overview_full": get("/api/v1/overview", {"format": "md", "full": "1"}).decode("utf-8"),
            "hosts.yaml": get("/api/v1/export/hosts.yaml").decode("utf-8"),
            "projects.yaml": get("/api/v1/export/projects.yaml").decode("utf-8"),
        }
    index = {
        "version": CACHE_VERSION,
        "url": url,
        "synced_at": int(time.time() * 1000),
        "overview": overview,
        "assets": assets,
        "texts": texts,
    }
    write_atomic(root / "index.json", json.dumps(index, ensure_ascii=False).encode("utf-8"))
    used = {f["sha256"] for a in assets.values() for f in a["files"]}
    if blob_dir.is_dir():
        for p in blob_dir.iterdir():
            if p.name not in used:
                p.unlink()
    return OfflineCache(root, index), updated


def instructions_for(agent: str, assets: Dict[str, Any]) -> str:
    """合并可见 profile 中的 conventions_md，并追加该 Agent 的 conventions_extra。"""
    parts: List[str] = []
    for key in sorted(k for k in assets if k.startswith("profile/")):
        spec = assets[key].get("spec") or {}
        for text in (spec.get("conventions_md"), (spec.get("conventions_extra") or {}).get(agent)):
            if text and str(text).strip():
                parts.append(str(text).strip())
    return "\n\n".join(parts) + "\n" if parts else ""


def apply_install(
    snap: OfflineCache, agents: List[str], targets: Dict[str, Tuple[Path, Path]], record_path: Path, adopt: bool
) -> Tuple[List[str], List[str]]:
    """把技能与全局指令安装到各 Agent。返回 (变更, 需要处理的提示)。"""
    record = load_json_file(record_path) or {}
    installed: Dict[str, Dict[str, Any]] = dict(record.get("installed") or {})
    done: List[str] = []
    notes: List[str] = []
    assets = snap.index["assets"]
    wanted: Set[str] = set()

    def save() -> None:
        write_private_json(record_path, {"installed": installed})

    for agent in agents:
        instructions_path, skills_dir = targets[agent]
        for key in sorted(k for k in assets if k.startswith("skill/")):
            asset = assets[key]
            if not asset["files"]:
                continue
            dest = skills_dir / asset["slug"]
            wanted.add(str(dest))
            result, detail = install_skill_tree(dest, asset, snap.read_blob)
            if result == "unmanaged" and adopt:
                result, detail = install_skill_tree(dest, asset, snap.read_blob, force=True)
            if result == "unmanaged":
                notes.append(f"{dest} 由其他工具管理，未改动（接管请加 --adopt）")
                continue
            if result == "modified":
                notes.append(f"{dest} 有未推送的本地修改: {', '.join(detail)}（用 ar.py push 写回）")
            if result == "installed":
                done.append(f"安装 {key} -> {dest}")
            if str(dest) not in installed:
                installed[str(dest)] = {"agent": agent, "kind": "skill"}
                save()
            if result != "modified":
                failure = install_node_deps(dest, bool({"package.json", "package-lock.json"}.intersection(detail)))
                if failure:
                    notes.append(failure)

        text = instructions_for(agent, assets)
        if text:
            entry = str(instructions_path)
            wanted.add(entry)
            data = text.encode("utf-8")
            sha = sha256_bytes(data)
            cur = sha256_file(instructions_path) if instructions_path.is_file() else None
            known = (installed.get(entry) or {}).get("sha256")
            if cur not in (None, sha, known) and not (adopt and known is None):
                notes.append(
                    f"{entry} " + ("有本地修改，未覆盖" if known else "由其他工具管理，未改动（接管请加 --adopt）")
                )
            else:
                if cur != sha:
                    write_atomic(instructions_path, data, 0o644)
                    done.append(f"写入全局指令 -> {entry}")
                if known != sha:
                    installed[entry] = {"agent": agent, "kind": "instructions", "sha256": sha}
                    save()

    for entry in sorted(e for e, meta in installed.items() if meta.get("agent") in agents and e not in wanted):
        if remove_installed(entry, installed[entry]):
            done.append(f"移除 {entry}（已删除或不再可见）")
            del installed[entry]
            save()
        else:
            notes.append(f"{entry} 已从资产库移除，但本地有修改，已保留")
    return done, notes


def remove_installed(entry: str, meta: Dict[str, Any], force: bool = False) -> bool:
    path = Path(entry)
    if meta.get("kind") == "skill":
        return uninstall_skill_tree(path, force=force)
    if path.is_file():
        if not force and sha256_file(path) != meta.get("sha256"):
            return False
        path.unlink()
    return True


def assert_outside_git(path: Path) -> None:
    for parent in [path, *path.parents]:
        if (parent / ".git").exists():
            raise AssetroomError(
                f"缓存目录 {path} 位于 Git 工作区 {parent} 内，凭据可能被误提交；请用 ASSETROOM_CACHE_DIR 指定其他位置"
            )


def acquire_sync_lock(path: Path) -> bool:
    path.parent.mkdir(parents=True, exist_ok=True)
    if os.name != "nt":
        os.chmod(path.parent, 0o700)
    for _ in range(2):
        try:
            os.close(os.open(str(path), os.O_CREAT | os.O_EXCL | os.O_WRONLY))
            return True
        except FileExistsError:
            try:
                if time.time() - path.stat().st_mtime < 600:
                    return False
                path.unlink()  # 上次同步异常退出
            except OSError:
                return False
    return False


def run_sync(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    home = Path(args.home).resolve() if args.home else None
    base = cache_root(home)
    targets = agent_targets(home)
    agents = select_agents(args.target, targets)
    root = OfflineCache.dir_for(url, token, home)
    prev = OfflineCache.load(root)
    if args.if_stale and prev:
        if 0 <= time.time() - int(prev.index["synced_at"]) / 1000 < parse_duration(args.if_stale):
            return 0
    assert_outside_git(base.resolve())
    lock = base / "sync.lock"
    if not acquire_sync_lock(lock):
        raise AssetroomError("另一个 sync 正在进行，请稍后重试", code="sync_busy")
    try:
        snap, updated = build_snapshot(url, token, root, prev, timeout=15 if args.if_stale else 60)
        total = len(snap.index["assets"])
        if prev and prev.index["assets"] and not total:
            raise AssetroomError("服务端返回 0 项可见资产，已保留本地技能与指令；请确认该环境的授权")
        done, notes = apply_install(snap, agents, targets, base / "installed.json", args.adopt)
        script = api_request(url, token, "GET", "/ar.py", timeout=15, allow_cache=False)[0]
        script_path = (home or Path.home()) / ".local" / "bin" / "ar.py"
        if script.startswith(b"#!") and (not script_path.is_file() or script_path.read_bytes() != script):
            write_atomic(script_path, script, 0o755)
            done.append(f"更新 {script_path}")
    except OSError as exc:
        raise AssetroomError(f"写入本地文件失败: {exc}") from None
    finally:
        try:
            lock.unlink()
        except OSError:
            pass
    if not args.if_stale:
        print(f"已同步 {total} 项资产（更新 {updated} 项），缓存: {root}")
        print(f"安装目标: {', '.join(agents) or '无'}")
    for line in done:
        print(f"- {line}")
    for line in notes:
        sys.stderr.write(f"提示: {line}\n")
    return 0


def cmd_sync(args: argparse.Namespace) -> int:
    try:
        return run_sync(args)
    except AssetroomError as exc:
        if not args.if_stale:
            raise
        sys.stderr.write(f"提示: assetroom 同步未完成，继续使用现有内容: {exc}\n")
        return 0


def cmd_logout(args: argparse.Namespace) -> int:
    base = cache_root()
    record_path = base / "installed.json"
    installed = dict((load_json_file(record_path) or {}).get("installed") or {})
    kept = {e: m for e, m in installed.items() if not remove_installed(e, m, force=args.force)}
    for entry in kept:
        sys.stderr.write(f"提示: {entry} 有本地修改，已保留（放弃修改请加 --force）\n")
    if base.is_dir():
        for p in base.iterdir():
            if (p / "index.json").is_file() or (p / "blobs").is_dir():
                shutil.rmtree(p)
        if kept:
            write_private_json(record_path, {"installed": kept})
        elif record_path.is_file():
            record_path.unlink()
    for conf in (Path.cwd() / LOCAL_CONFIG_FILE, user_config_path()):
        if conf.is_file():
            conf.unlink()
    print(f"已清除授权码、离线缓存与 {len(installed) - len(kept)} 项受管技能和指令。")
    print("授权码在服务端仍有效；如需作废，请在管理后台撤销该环境。")
    if os.environ.get("ASSETROOM_TOKEN"):
        print("当前会话仍设置了环境变量 ASSETROOM_TOKEN，请自行取消。")
    return 0


def cmd_exec(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    cmd_list_args = list(args.command)
    if cmd_list_args and cmd_list_args[0] == "--":
        cmd_list_args = cmd_list_args[1:]
    if not cmd_list_args:
        raise AssetroomError("请在 -- 之后提供要执行的命令，例如: ar.py exec --cred my-key -- env")

    child_env = os.environ.copy()
    temp_root = Path(tempfile.mkdtemp(prefix="assetroom-cred-"))
    if os.name != "nt":
        os.chmod(temp_root, 0o700)

    try:
        has_files = False
        for raw_cred in args.cred:
            slug = raw_cred.strip().lower()
            if "/" in slug:
                k, slug = parse_asset_ref(slug)
                if k != "credential":
                    raise AssetroomError(f"exec 仅支持 credential 资产，收到 {raw_cred}")
            raw, _ = api_request(url, token, "GET", f"/api/v1/assets/credential/{slug}")
            asset = json.loads(raw.decode("utf-8"))
            spec = asset.get("spec") or {}

            for k, v in (spec.get("env") or {}).items():
                child_env[str(k)] = str(v)

            if spec.get("token"):
                var_name = spec.get("env_var") or ("ASSETROOM_CRED_" + slug.upper().replace("-", "_").replace(".", "_"))
                child_env[str(var_name)] = str(spec["token"])

            files = asset.get("files") or []
            if files:
                has_files = True
                cred_dir = temp_root / slug
                cred_dir.mkdir(parents=True, exist_ok=True)
                if os.name != "nt":
                    os.chmod(cred_dir, 0o700)
                arch_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/credential/{slug}/archive.tar.gz")
                extracted = extract_tar_gz_safely(arch_raw, cred_dir)
                for rel in extracted:
                    fp = cred_dir / rel
                    if os.name != "nt":
                        os.chmod(fp, 0o600)
                dir_var = "ASSETROOM_CRED_DIR_" + slug.upper().replace("-", "_").replace(".", "_")
                child_env[dir_var] = str(cred_dir)
                if len(extracted) == 1:
                    only_file = cred_dir / next(iter(extracted))
                    file_var = "ASSETROOM_CRED_FILE_" + slug.upper().replace("-", "_").replace(".", "_")
                    child_env[file_var] = str(only_file)
                    if spec.get("credential_type") == "ssh":
                        child_env.setdefault("ASSETROOM_SSH_KEY", str(only_file))
        if has_files:
            child_env["ASSETROOM_CRED_TMPDIR"] = str(temp_root)

        proc = subprocess.run(cmd_list_args, env=child_env)
        return int(proc.returncode)
    finally:
        shutil.rmtree(temp_root, ignore_errors=True)


def extract_git_entries_from_credential(slug: str, spec: Dict[str, Any]) -> List[Tuple[str, str, str]]:
    """返回 [(host, username, token), ...] 列表。"""
    entries: List[Tuple[str, str, str]] = []
    env_map = dict(spec.get("env") or {})
    tok = str(spec.get("token") or "")

    gh_tok = env_map.get("GITHUB_TOKEN") or env_map.get("GH_TOKEN") or (tok if "github" in slug else "")
    if gh_tok:
        user = str(spec.get("git_user") or "x-access-token")
        entries.append(("github.com", user, str(gh_tok)))

    cnb_tok = env_map.get("CNB_TOKEN") or (tok if "cnb" in slug else "")
    if cnb_tok:
        user = str(spec.get("git_user") or "cnb")
        entries.append(("cnb.cool", user, str(cnb_tok)))

    gl_tok = env_map.get("GITLAB_TOKEN") or ""
    if gl_tok and spec.get("git_host"):
        entries.append((str(spec["git_host"]), str(spec.get("git_user") or "oauth2"), str(gl_tok)))

    if not entries and spec.get("git_host") and (tok or env_map.get("GIT_TOKEN")):
        entries.append((
            str(spec["git_host"]),
            str(spec.get("git_user") or "x-access-token"),
            str(tok or env_map["GIT_TOKEN"]),
        ))
    return entries


def cmd_setup_git(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    cred_file = Path.home() / ".git-credentials"
    existing_lines: List[str] = []
    if cred_file.is_file():
        existing_lines = [ln.strip() for ln in cred_file.read_text(encoding="utf-8").splitlines() if ln.strip()]

    configured_hosts: List[str] = []
    for raw_cred in args.cred:
        slug = raw_cred.strip().lower()
        if "/" in slug:
            k, slug = parse_asset_ref(slug)
            if k != "credential":
                raise AssetroomError(f"setup-git 仅接受 credential 资产，收到 {raw_cred}")
        raw, _ = api_request(url, token, "GET", f"/api/v1/assets/credential/{slug}")
        asset = json.loads(raw.decode("utf-8"))
        entries = extract_git_entries_from_credential(slug, asset.get("spec") or {})
        if not entries:
            raise AssetroomError(f"credential/{slug} 中未找到可识别的 Git 令牌字段（如 GITHUB_TOKEN / CNB_TOKEN / git_host）")

        for host, user, secret in entries:
            encoded_user = urllib.parse.quote(user, safe="")
            encoded_secret = urllib.parse.quote(secret, safe="")
            new_line = f"https://{encoded_user}:{encoded_secret}@{host}"
            existing_lines = [ln for ln in existing_lines if not ln.endswith(f"@{host}")]
            existing_lines.append(new_line)
            configured_hosts.append(host)

    write_atomic(cred_file.resolve(), ("\n".join(existing_lines) + "\n").encode("utf-8"))

    # 先写入空值重置系统级 gitconfig 中预置的 manager/osxkeychain 等交互式 helper，避免无头 Agent 进程挂起
    subprocess.run(["git", "config", "--global", "--replace-all", "credential.helper", ""], check=True)
    subprocess.run(
        ["git", "config", "--global", "--add", "credential.helper", f'store --file="{cred_file.as_posix()}"'],
        check=True,
    )
    if not args.no_https_rewrite:
        for host in sorted(set(configured_hosts)):
            subprocess.run(
                ["git", "config", "--global", "--replace-all", f"url.https://{host}/.insteadOf", f"git@{host}:"],
                check=True,
            )
            subprocess.run(
                ["git", "config", "--global", "--add", f"url.https://{host}/.insteadOf", f"ssh://git@{host}/"],
                check=True,
            )

    print(f"已装配 Git HTTPS 凭据（域名: {', '.join(sorted(set(configured_hosts)))}，已启用 SSH->HTTPS 自动重写）")
    return 0


def cmd_setup_ssh(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    ssh_dir = Path.home() / ".ssh"
    ssh_dir.mkdir(parents=True, exist_ok=True)
    if os.name != "nt":
        os.chmod(ssh_dir, 0o700)

    installed_slugs: List[str] = []
    for raw_cred in args.cred:
        slug = raw_cred.strip().lower()
        if "/" in slug:
            k, slug = parse_asset_ref(slug)
            if k != "credential":
                raise AssetroomError(f"setup-ssh 仅接受 credential 资产，收到 {raw_cred}")
        raw, _ = api_request(url, token, "GET", f"/api/v1/assets/credential/{slug}")
        asset = json.loads(raw.decode("utf-8"))
        spec = asset.get("spec") or {}
        files = asset.get("files") or []

        safe_slug = slug.replace(".", "_")
        key_dest = ssh_dir / f"assetroom_{safe_slug}_key"
        conf_dest = ssh_dir / f"assetroom_{safe_slug}.conf"

        extracted_dir = Path(tempfile.mkdtemp(prefix="ar-ssh-"))
        try:
            key_written = False
            config_text = str(spec.get("ssh_config") or "")
            if files:
                arch_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/credential/{slug}/archive.tar.gz")
                extracted = extract_tar_gz_safely(arch_raw, extracted_dir)
                for rel in sorted(extracted):
                    fp = extracted_dir / rel
                    name_low = Path(rel).name.lower()
                    if name_low in ("config", "ssh_config") or name_low.endswith(".conf"):
                        if not config_text:
                            config_text = fp.read_text(encoding="utf-8")
                    elif not name_low.endswith(".pub") and not key_written:
                        write_atomic(key_dest, fp.read_bytes())
                        key_written = True

            if not key_written and spec.get("private_key"):
                key_text = str(spec["private_key"]).rstrip() + "\n"
                write_atomic(key_dest, key_text.replace("\r\n", "\n").encode("utf-8"))
                key_written = True

            if not key_written:
                raise AssetroomError(f"credential/{slug} 中未包含 SSH 私钥文件或 private_key 字段")

            key_posix = key_dest.as_posix()
            conf_lines = [
                f"# Managed by assetroom ({slug})",
            ]
            if config_text.strip():
                for ln in config_text.splitlines():
                    stripped = ln.strip()
                    if stripped.lower().startswith("identityfile "):
                        continue
                    conf_lines.append(ln)
                conf_lines.append("")
            elif spec.get("ssh_host"):
                host_alias = str(spec.get("ssh_alias") or slug)
                conf_lines.extend([
                    f"Host {host_alias}",
                    f"  HostName {spec['ssh_host']}",
                    f"  User {spec.get('ssh_user') or 'root'}",
                    f"  Port {spec.get('ssh_port') or 22}",
                ])

            # 为该配置片段中声明的所有具体 Host 自动绑定该私钥
            conf_lines.extend([
                "Host *",
                f"  IdentityFile {key_posix}",
                "  StrictHostKeyChecking accept-new",
            ])
            write_utf8_lf(conf_dest, "\n".join(conf_lines) + "\n")
            if os.name != "nt":
                os.chmod(conf_dest, 0o600)
            installed_slugs.append(slug)
        finally:
            shutil.rmtree(extracted_dir, ignore_errors=True)

    main_conf = ssh_dir / "config"
    include_directive = "Include ~/.ssh/assetroom_*.conf"
    cur_main = main_conf.read_text(encoding="utf-8") if main_conf.is_file() else ""
    if include_directive not in cur_main:
        write_utf8_lf(main_conf, include_directive + "\n\n" + cur_main)
        if os.name != "nt":
            os.chmod(main_conf, 0o600)

    print(f"已装配 SSH 凭据与主机配置: {', '.join(installed_slugs)} -> {ssh_dir}")
    return 0


def project_refs(spec: Dict[str, Any], field: str) -> List[str]:
    """收集项目及其各主机实例 (instances) 中的 host 或 deploy_ref，去重并保持登记顺序。"""
    out: List[str] = []
    for src in [spec] + list(spec.get("instances") or []):
        v = str(src.get(field) or "").strip().lower()
        if v and v not in out:
            out.append(v)
    return out


def cmd_workon(args: argparse.Namespace) -> int:
    url, token = resolve_credentials(args)
    raw_ref = args.project.strip().lower().strip("/")
    if "/" in raw_ref:
        k, slug = parse_asset_ref(raw_ref)
        if k != "project":
            raise AssetroomError(f"workon 仅接受项目标识（如 demo-service 或 project/demo-service），收到 {args.project}")
    else:
        slug = raw_ref

    ov_raw, _ = api_request(url, token, "GET", "/api/v1/overview", query={"format": "json"})
    ov = json.loads(ov_raw.decode("utf-8"))
    vis_by_key: Dict[str, Dict[str, Any]] = {f"{a['kind']}/{a['slug']}": a for a in (ov.get("assets") or [])}

    proj_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/project/{slug}")
    proj = json.loads(proj_raw.decode("utf-8"))
    pspec = proj.get("spec") or {}

    # 检查可见范围内是否存在双向 deploys 关联条目（如 demo <-> demo-dev）
    partner_projects: List[Dict[str, Any]] = []
    candidate_partners: Set[str] = set()
    for rel in (pspec.get("relations") or []):
        if str(rel.get("kind", "")).lower() == "deploys" and rel.get("to"):
            candidate_partners.add(str(rel["to"]).lower())
    for a in (ov.get("assets") or []):
        if a["kind"] == "project" and a["slug"] != slug and (
            a["slug"] in candidate_partners
            or a["slug"] == f"{slug}-dev"
            or slug == f"{a['slug']}-dev"
        ):
            try:
                pr_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/project/{a['slug']}")
                pr_obj = json.loads(pr_raw.decode("utf-8"))
                pr_rels = (pr_obj.get("spec") or {}).get("relations") or []
                is_deploys_pair = (a["slug"] in candidate_partners) or any(
                    str(r.get("kind", "")).lower() == "deploys" and str(r.get("to", "")).lower() == slug
                    for r in pr_rels
                )
                if is_deploys_pair:
                    partner_projects.append(pr_obj)
            except AssetroomError:
                pass

    all_projs = [proj] + partner_projects
    eff_slugs = {p["slug"] for p in all_projs}

    # 收集关联宿主机
    host_slugs: List[str] = []
    for p in all_projs:
        for h in project_refs(p.get("spec") or {}, "host"):
            if h not in host_slugs:
                host_slugs.append(h)
    hosts_detail: List[Dict[str, Any]] = []
    for h in host_slugs:
        if f"host/{h}" in vis_by_key:
            hr, _ = api_request(url, token, "GET", f"/api/v1/assets/host/{h}")
            hosts_detail.append(json.loads(hr.decode("utf-8")))

    # 收集关联外层部署包
    deploy_slugs: List[str] = []
    for p in all_projs:
        sp = p.get("spec") or {}
        refs = project_refs(sp, "deploy_ref")
        if not refs and not sp.get("instances"):
            refs = [p["slug"]]
        for dr in refs:
            if dr not in deploy_slugs:
                deploy_slugs.append(dr)
    deploys_status: List[Dict[str, Any]] = []
    for ds in deploy_slugs:
        if f"deploy/{ds}" in vis_by_key:
            dr_raw, _ = api_request(url, token, "GET", f"/api/v1/assets/deploy/{ds}")
            d_obj = json.loads(dr_raw.decode("utf-8"))
            deploys_status.append({
                "slug": ds,
                "visible": True,
                "revision": d_obj.get("revision"),
                "files": [f.get("path") for f in (d_obj.get("files") or [])],
            })
        else:
            deploys_status.append({"slug": ds, "visible": False, "revision": None, "files": []})

    # 收集关联凭据就绪状态（绝不拉取或打印密钥明文，仅通过可见总览判断就绪态）
    cred_slugs: List[str] = []
    for p in all_projs:
        for cr in ((p.get("spec") or {}).get("credential_refs") or []):
            cs = str(cr).strip().lower()
            if cs and cs not in cred_slugs:
                cred_slugs.append(cs)
    for a in (ov.get("assets") or []):
        if a["kind"] == "credential":
            if any(f"project:{es}" in (a.get("tags") or []) for es in eff_slugs):
                if a["slug"] not in cred_slugs:
                    cred_slugs.append(a["slug"])
    credentials_status = [
        {
            "slug": cs,
            "ready": f"credential/{cs}" in vis_by_key,
            "summary": vis_by_key[f"credential/{cs}"].get("summary", "") if f"credential/{cs}" in vis_by_key else "",
        }
        for cs in cred_slugs
    ]

    # 收集关联外部指针与小文件
    related_pointers = [
        a for a in (ov.get("assets") or [])
        if a["kind"] in ("pointer", "file") and any(f"project:{es}" in (a.get("tags") or []) for es in eff_slugs)
    ]

    if args.json:
        payload = {
            "project": proj,
            "partner_projects": partner_projects,
            "hosts": hosts_detail,
            "deploys": deploys_status,
            "credentials": credentials_status,
            "pointers_and_files": related_pointers,
        }
        sys.stdout.write(json.dumps(payload, ensure_ascii=False, indent=2) + "\n")
        return 0

    print(f"# 项目聚焦简报: {proj.get('title')} (`project/{slug}`, rev {proj.get('revision')})\n")
    archive = pspec.get("archive")
    if archive:
        print(f"> **该项目已于 {format_day(archive['archived_at'])} 归档，不再使用。** 原因：{archive['reason']}")
        for key, title in (("location", "源码与数据位置"), ("restore", "恢复要点")):
            if archive.get(key):
                print(f"> {title}：{archive[key]}")
        print("")
    for p in all_projs:
        sp = p.get("spec") or {}
        label = "主项目" if p["slug"] == slug else f"关联项目 (`project/{p['slug']}`)"
        print(f"## {label}: {p.get('title')}")
        if sp.get("description"):
            print(f"- **职责描述**: {sp['description']}")
        for field_k, field_label in [
            ("repository", "源码仓库"),
            ("code_path", "开发路径"),
            ("host", "运行主机"),
            ("runtime", "运行模型"),
            ("deploy", "部署路径"),
            ("access_url", "访问入口"),
        ]:
            if sp.get(field_k):
                print(f"- **{field_label}**: `{sp[field_k]}`")
        if sp.get("instances"):
            print("- **各主机部署**:")
            for inst in sp["instances"]:
                parts = [f"`{inst[k]}`" for k in ("runtime", "deploy", "code_path", "access_url") if inst.get(k)]
                note = f" — {inst['note']}" if inst.get("note") else ""
                print(f"  - `{inst.get('host', '-')}`: {' '.join(parts)}{note}")
        if sp.get("repositories"):
            print("- **包含的仓库**:")
            for repo in sp["repositories"]:
                path_txt = f" (`{repo['code_path']}`)" if repo.get("code_path") else ""
                print(f"  - **{repo.get('name', '-')}** `{repo.get('repository', '-')}`{path_txt} — {repo.get('description', '')}")
        if sp.get("relations"):
            rels_txt = ", ".join(f"{r.get('kind')} -> {r.get('to')}" for r in sp["relations"])
            print(f"- **上下游关系**: {rels_txt}")
        print("")

    if hosts_detail:
        print("## 关联宿主机")
        for h in hosts_detail:
            hs = h.get("spec") or {}
            ip_val = hs.get("ip") or hs.get("IP") or "-"
            print(f"- `host/{h['slug']}` **{h.get('title')}** (IP: `{ip_val}`, 平台: `{hs.get('platform', '-')}`)")
            if hs.get("description"):
                print(f"  {hs['description']}")
            if hs.get("runbook_md"):
                print(f"  维护说明: `python3 ar.py get host/{h['slug']}`")
        print("")

    print("## 关联凭据就绪状态")
    if not credentials_status:
        print("- （该项目未声明专用凭据引用）")
    else:
        for c in credentials_status:
            if c["ready"]:
                desc = f" — {c['summary']}" if c["summary"] else ""
                print(f"- [已就绪] `credential/{c['slug']}`{desc}")
            else:
                print(f"- [未放行] `credential/{c['slug']}`（默认受 sensitive 保护；如当前任务确需使用，请告知管理员在后台该环境详情页一键放行）")
    print("")

    print("## 外层部署包 (`deploy/*`)")
    for d in deploys_status:
        if d["visible"]:
            files_preview = ", ".join(d["files"][:8]) + (" ..." if len(d["files"]) > 8 else "")
            print(f"- [可拉取] `deploy/{d['slug']}` (rev {d['revision']}, 文件: {files_preview})")
            print(f"  拉取命令: `python3 ar.py pull deploy/{d['slug']} -o ./deploy-{d['slug']}`")
        else:
            print(f"- [未放行或未登记] `deploy/{d['slug']}`（若存在敏感运行配置，需管理员在后台一键放行后方可拉取）")
    print("")

    if related_pointers:
        print("## 关联备份指针与附加文件")
        for rp in related_pointers:
            print(f"- `{rp['kind']}/{rp['slug']}` **{rp.get('title')}** — {rp.get('summary', '')}")
        print("")

    if pspec.get("runbook_md"):
        print("## 开工说明 (`runbook_md`)\n")
        print(str(pspec["runbook_md"]).strip())
        print("")

    return 0


SKIP_WALK_DIRS = {".git", "node_modules", ".venv", "venv", "__pycache__", ".cache", "dist", "build", "target"}


def cmd_status(args: argparse.Namespace) -> int:
    root = Path(args.dir).resolve()
    if not root.exists():
        raise AssetroomError(f"目录不存在: {root}")

    found_dirs: List[Path] = []
    for cur_root, dirs, files in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in SKIP_WALK_DIRS)
        if STATE_FILENAME in files:
            found_dirs.append(Path(cur_root))

    remote_revs: Dict[str, int] = {}
    remote_checked = False
    if found_dirs and not args.offline:
        try:
            url, token = resolve_credentials(args)
            ov_raw, _ = api_request(url, token, "GET", "/api/v1/overview", query={"format": "json"})
            ov = json.loads(ov_raw.decode("utf-8"))
            for a in (ov.get("assets") or []):
                remote_revs[f"{a['kind']}/{a['slug']}"] = int(a["revision"])
            remote_checked = True
        except AssetroomError:
            remote_checked = False

    entries: List[Dict[str, Any]] = []
    has_dirty = False
    for d in found_dirs:
        state, _, added, modified, removed = compute_local_dir_diff(d)
        kind = str(state.get("kind", ""))
        slug = str(state.get("slug", ""))
        base_rev = int(state.get("base_revision", 0))
        ref = f"{kind}/{slug}"
        rel_dir = "." if d == root else d.relative_to(root).as_posix()
        dirty = bool(added or modified or removed)
        if dirty:
            has_dirty = True
        rem_rev = remote_revs.get(ref) if remote_checked else None
        entries.append({
            "dir": rel_dir,
            "asset": ref,
            "base_revision": base_rev,
            "remote_revision": rem_rev,
            "dirty": dirty,
            "behind_remote": (rem_rev is not None and rem_rev > base_rev),
            "added": added,
            "modified": modified,
            "removed": removed,
        })

    if args.json:
        sys.stdout.write(json.dumps({"root": str(root), "remote_checked": remote_checked, "workspaces": entries}, ensure_ascii=False, indent=2) + "\n")
        return 0

    if not entries:
        print(f"当前工作区 ({root}) 下未发现已通过 ar.py pull / skill install 拉取的资产目录。")
        return 0

    print(f"工作区资产状态扫描 ({root}):")
    for e in entries:
        flags: List[str] = []
        if e["dirty"]:
            flags.append(f"本地修改 +{len(e['added'])} ~{len(e['modified'])} -{len(e['removed'])}")
        else:
            flags.append("本地干净")
        if e["remote_revision"] is not None:
            if e["behind_remote"]:
                flags.append(f"服务端有新版本 rev {e['remote_revision']} > 本地基线 rev {e['base_revision']}")
            else:
                flags.append(f"与服务端同步 rev {e['base_revision']}")
        else:
            flags.append(f"本地基线 rev {e['base_revision']}")
        print(f"- [{'; '.join(flags)}] `{e['asset']}` -> `{e['dir']}`")
        for f in e["added"]:
            print(f"    + {f}")
        for f in e["modified"]:
            print(f"    ~ {f}")
        for f in e["removed"]:
            print(f"    - {f}")

    if has_dirty:
        print("\n提示：发现未推送的本地资产变更。若属于需沉淀的规范/Skill 变更或已在线上部署验证生效的 deploy 配置，请执行 `python3 ar.py push <目录> -m \"变更说明\"` 写回资产库。")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="ar.py", description="assetroom 环境端无依赖资产工具")
    parser.add_argument("--url", help="服务端 URL（默认读 ASSETROOM_URL 或本地配置）")
    parser.add_argument("--token", help="环境授权码（默认读 ASSETROOM_TOKEN 或本地配置）")
    sub = parser.add_subparsers(dest="subcmd", required=True)

    p_login = sub.add_parser("login", help="保存服务 URL 与环境授权码并验证连通性")
    p_login.add_argument("--local", action="store_true", help="写入当前目录 .assetroom.json 而非用户目录")
    p_login.set_defaults(func=cmd_login)

    p_sync = sub.add_parser("sync", help="同步全部可见资产到离线缓存，并安装全局技能与指令")
    p_sync.add_argument("--target", help="安装到哪些 Agent：claude,codex,agy 或 none（默认为本机已有的 Agent）")
    p_sync.add_argument("--if-stale", metavar="时长", help="缓存未超过该时长（如 1h）则直接返回；同步失败不报错")
    p_sync.add_argument("--adopt", action="store_true", help="接管已存在但不是由 ar.py 安装的技能目录与指令文件")
    p_sync.add_argument("--home", help="改为输出到指定目录下，用于隔离比对")
    p_sync.set_defaults(func=cmd_sync)

    p_logout = sub.add_parser("logout", help="清除本机授权码、离线缓存、受管技能与指令")
    p_logout.add_argument("--force", action="store_true", help="同时删除有本地修改的受管技能与指令")
    p_logout.set_defaults(func=cmd_logout)

    p_who = sub.add_parser("whoami", help="查看当前环境身份与权限")
    p_who.add_argument("--json", action="store_true")
    p_who.set_defaults(func=cmd_whoami)

    p_ov = sub.add_parser("overview", help="查看当前环境可见资产总览")
    p_ov.add_argument("--json", action="store_true", help="输出 JSON 而非 Markdown")
    p_ov.add_argument("--full", action="store_true", help="展开完整 256 字摘要（默认单行精简展示）")
    p_ov.set_defaults(func=cmd_overview)

    p_wo = sub.add_parser("workon", help="聚焦单个目标项目，聚合展示项目详情、宿主机、部署包、备份指针、凭据就绪态与开工说明")
    p_wo.add_argument("project", help="项目 slug（如 demo-service 或 project/demo-service）")
    p_wo.add_argument("--json", action="store_true", help="输出结构化 JSON")
    p_wo.set_defaults(func=cmd_workon)

    p_st = sub.add_parser("status", help="扫描当前工作区下所有已拉取资产目录的本地修改与远端版本差异")
    p_st.add_argument("dir", nargs="?", default=".", help="扫描根目录（默认当前目录）")
    p_st.add_argument("--offline", action="store_true", help="仅做本地哈希比对，不请求服务端最新版本号")
    p_st.add_argument("--json", action="store_true", help="输出结构化 JSON")
    p_st.set_defaults(func=cmd_status)

    p_ls = sub.add_parser("list", help="筛选可见资产列表")
    p_ls.add_argument("--kind", help="按资产类型过滤（支持逗号分隔）")
    p_ls.add_argument("--tag", action="append", help="按标签过滤（可多次指定）")
    p_ls.add_argument("--q", help="关键词搜索")
    p_ls.add_argument("--archived", action="store_true", help="只列出已归档项目（默认不显示）")
    p_ls.add_argument("--json", action="store_true")
    p_ls.set_defaults(func=cmd_list)

    p_exp = sub.add_parser("export", help="导出过滤后的 hosts.yaml 或 projects.yaml")
    p_exp.add_argument("target", choices=["hosts", "projects"])
    p_exp.add_argument("-o", "--output", help="输出文件路径")
    p_exp.set_defaults(func=cmd_export)

    p_get = sub.add_parser("get", help="读取单个资产详情或内部文件")
    p_get.add_argument("asset", help="<kind>/<slug>")
    p_get.add_argument("--rev", type=int, help="读取指定历史版本号")
    p_get.add_argument("--raw", help="直接下载资产内的指定相对文件路径")
    p_get.add_argument("-o", "--output", help="搭配 --raw 保存到文件")
    p_get.add_argument("--env-export", action="store_true", help="对 credential 输出 shell export 语句")
    p_get.set_defaults(func=cmd_get)

    p_set = sub.add_parser("set", help="新建或更新结构化资产元数据与 spec")
    p_set.add_argument("asset", help="<kind>/<slug>")
    p_set.add_argument("--title", help="资产标题")
    p_set.add_argument("--summary", help="单行摘要")
    p_set.add_argument("--tags", help="逗号分隔的标签列表")
    p_set.add_argument("--spec-json", help="内联 JSON 字符串")
    p_set.add_argument("--spec-file", help="spec JSON 文件路径（传 - 从 stdin 读取）")
    p_set.add_argument("--base-rev", type=int, help="显式指定 base_revision（默认自动查询当前版本）")
    p_set.add_argument("-m", "--message", help="版本变更说明")
    p_set.set_defaults(func=cmd_set)

    p_arc = sub.add_parser("archive", help="归档停用的项目：保留资料，但不再出现在默认清单、导出与同步中")
    p_arc.add_argument("project", help="项目 slug")
    p_arc.add_argument("--reason", required=True, help="停用原因")
    p_arc.add_argument("--location", help="源码与数据存放位置")
    p_arc.add_argument("--restore", help="恢复要点")
    p_arc.add_argument("--date", help="归档日期 YYYY-MM-DD（默认今天；再次归档时保留原日期）")
    p_arc.add_argument("-m", "--message", help="版本变更说明")
    p_arc.set_defaults(func=cmd_archive)

    p_unarc = sub.add_parser("unarchive", help="把已归档项目恢复为在用")
    p_unarc.add_argument("project", help="项目 slug")
    p_unarc.add_argument("-m", "--message", help="版本变更说明")
    p_unarc.set_defaults(func=cmd_unarchive)

    p_del = sub.add_parser("delete", help="软删除资产")
    p_del.add_argument("asset", help="<kind>/<slug>")
    p_del.add_argument("--base-rev", type=int, help="显式指定 base_revision")
    p_del.add_argument("-m", "--message", help="删除原因")
    p_del.set_defaults(func=cmd_delete)

    p_pull = sub.add_parser("pull", help="拉取并解包 deploy / skill / file 资产")
    p_pull.add_argument("asset", help="<kind>/<slug>")
    p_pull.add_argument("-o", "--output", help="输出目录或文件路径")
    p_pull.set_defaults(func=cmd_pull)

    p_diff = sub.add_parser("diff", help="查看本地已拉取目录的文件变更")
    p_diff.add_argument("dir", nargs="?", default=".", help="本地目录路径")
    p_diff.add_argument("--remote", action="store_true", help="同时对比服务端最新版本与文本 diff")
    p_diff.set_defaults(func=cmd_diff)

    p_push = sub.add_parser("push", help="打包推送本地目录或文件资产")
    p_push.add_argument("first", help="目录路径，或 <kind>/<slug>")
    p_push.add_argument("second_path", nargs="?", help="当第一参数为 <kind>/<slug> 时指定本地目录或文件路径")
    p_push.add_argument("--title", help="资产标题")
    p_push.add_argument("--summary", help="单行摘要")
    p_push.add_argument("--tags", help="逗号分隔的标签列表")
    p_push.add_argument("--base-rev", type=int, help="显式指定 base_revision（新建传 0）")
    p_push.add_argument("-m", "--message", help="版本变更说明")
    p_push.add_argument("--vendor", action="store_true", help="由第三方技能仓库的生成脚本使用，允许更新 vendor 技能")
    p_push.set_defaults(func=cmd_push)

    p_skill = sub.add_parser("skill", help="管理环境中的 Skill 资产")
    skill_sub = p_skill.add_subparsers(dest="skill_cmd", required=True)
    p_si = skill_sub.add_parser("install", help="下载并安装 Skill 到指定 Agent 目录")
    p_si.add_argument("slug", help="Skill 标识（如 find-docs）")
    p_si.add_argument("--target", default="claude", help="claude | codex | agy | 自定义目录路径")
    p_si.add_argument("--global", dest="use_global", action="store_true", help="安装到用户全局目录而非当前项目目录")
    p_si.add_argument("--force", action="store_true", help="覆盖已有目录并放弃本地修改")
    p_si.set_defaults(func=cmd_skill_install)

    p_exec = sub.add_parser("exec", help="拉取凭据并注入子进程执行命令（不向终端回显密钥）")
    p_exec.add_argument("--cred", action="append", required=True, help="credential 资产 slug（可多次传入）")
    p_exec.add_argument("command", nargs=argparse.REMAINDER, help="-- 之后跟要执行的命令与参数")
    p_exec.set_defaults(func=cmd_exec)

    p_sgit = sub.add_parser("setup-git", help="装配 Git HTTPS 凭据并自动重写 SSH 仓库地址走 443 端口")
    p_sgit.add_argument("--cred", action="append", required=True, help="Git 令牌类 credential slug（如 github-pat、cnb-workspace）")
    p_sgit.add_argument("--no-https-rewrite", action="store_true", help="不配置 git@<host>: 到 https://<host>/ 的自动重写")
    p_sgit.set_defaults(func=cmd_setup_git)

    p_sssh = sub.add_parser("setup-ssh", help="装配受管 SSH 私钥与 ~/.ssh/config 主机连接配置")
    p_sssh.add_argument("--cred", action="append", required=True, help="SSH 类 credential slug（如 personal-ssh）")
    p_sssh.set_defaults(func=cmd_setup_ssh)

    return parser


def main(argv: Optional[List[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return int(args.func(args))
    except AssetroomError as exc:
        prefix = f"[{exc.code}] " if exc.code else ""
        sys.stderr.write(f"错误: {prefix}{exc}\n")
        return 1


if __name__ == "__main__":
    sys.exit(main())
