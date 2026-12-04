#!/usr/bin/env python3
# 本文件是维护者本机使用的 ChatGPT 订阅授权脚本：经 Cloudflare Access Service Token（或本机 dev 直连）访问管理接口，完成状态查询、回环回调换票或断开连接。
"""管理部署级 Sign in with ChatGPT 订阅连接（status / connect / disconnect）。"""

import argparse
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import webbrowser


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """禁止自动跟随重定向，避免 Cloudflare Service Token 请求头转发给其他主机。"""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class AdminAPIError(Exception):
    """封装管理接口返回的非 2xx 状态码与简要提示。"""

    def __init__(self, status, message):
        super().__init__(message)
        self.status = status
        self.message = message


class AdminClient:
    """封装与后端或管理看板代理的最小 HTTP JSON 通信，支持 Cloudflare Access Service Token。"""

    def __init__(self, base_url, api_prefix, cf_client_id="", cf_client_secret=""):
        self.base_url = base_url.rstrip("/")
        self.api_prefix = api_prefix.rstrip("/")
        self.opener = urllib.request.build_opener(NoRedirect())
        self.cf_client_id = cf_client_id
        self.cf_client_secret = cf_client_secret

    def request(self, method, path, payload=None, timeout=20):
        url = f"{self.base_url}{self.api_prefix}{path}"
        headers = {"Accept": "application/json", "User-Agent": "aether-chatgpt-auth"}
        if self.cf_client_id and self.cf_client_secret:
            headers["CF-Access-Client-Id"] = self.cf_client_id
            headers["CF-Access-Client-Secret"] = self.cf_client_secret
        data = None
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with self.opener.open(req, timeout=timeout) as resp:
                raw = resp.read()
                if not raw:
                    return None
                return json.loads(raw.decode("utf-8"))
        except urllib.error.HTTPError as err:
            body = err.read(512).decode("utf-8", errors="replace").strip()
            raise AdminAPIError(err.code, body or f"HTTP {err.code}") from None
        except urllib.error.URLError as err:
            raise AdminAPIError(0, f"无法连接 {self.base_url}：{err.reason}") from None


def infer_api_prefix(base_url):
    """直连本地后端（如 :8080）走 /admin/*；经看板代理（https 或 :5174）走 /api/admin/*。"""
    parsed = urllib.parse.urlparse(base_url)
    if parsed.path.rstrip("/").endswith("/api"):
        return ""
    if parsed.scheme == "https" or parsed.port == 5174:
        return "/api"
    return ""


def print_status(info):
    """格式化输出脱敏后的 ChatGPT 订阅连接状态。"""
    labels = {
        "connected": "已连接",
        "not_configured": "未连接",
        "unreadable": "无法解密（请核对 SERVICE_ENCRYPTION_KEY）",
    }
    status = info.get("status", "unknown")
    print(f"状态：{labels.get(status, status)}")
    account = info.get("account_email") or info.get("account_sub")
    if account:
        print(f"账号：{account}")
    if info.get("access_expires_at"):
        print(f"访问令牌有效期至：{info['access_expires_at']}（到期前由后端自动刷新）")
    if info.get("updated_at"):
        print(f"最近更新：{info['updated_at']}")


def wait_for_loopback_callback(redirect_uri, timeout_seconds):
    """在回环地址启动一次性 HTTP 监听，捕获 OpenAI 授权回调并返回完整回调 URL。"""
    parsed = urllib.parse.urlparse(redirect_uri)
    host = parsed.hostname or "127.0.0.1"
    port = parsed.port or 1455
    expected_path = parsed.path or "/auth/callback"
    received = {"url": None}
    done = threading.Event()

    class CallbackHandler(BaseHTTPRequestHandler):
        def do_GET(self):
            req = urllib.parse.urlparse(self.path)
            if req.path != expected_path:
                self.send_response(404)
                self.end_headers()
                return
            received["url"] = f"{parsed.scheme}://{host}:{port}{self.path}"
            done.set()
            body = (
                "<!doctype html><meta charset='utf-8'>"
                "<title>aether ChatGPT 授权</title>"
                "<body style='font-family:system-ui,sans-serif;padding:40px;color:#263d2d;background:#f4f1e5'>"
                "<h2>已收到授权回调</h2><p>请返回终端查看连接结果，现在可以关闭此页面。</p></body>"
            ).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, format, *args):
            # 不把含 code/state 的回调查询串打印到标准错误。
            return

    server = HTTPServer((host, port), CallbackHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, done, received


def prompt_manual_callback(redirect_uri):
    """端口被占用或指定 --manual 时，退回由维护者从浏览器地址栏粘贴完整回调 URL。"""
    print(f"浏览器跳转到 {redirect_uri} 时页面无法打开属正常现象。")
    print("请复制浏览器地址栏完整 URL 并粘贴到下方后回车：")
    callback_url = input("回调 URL：").strip()
    if not callback_url:
        raise ValueError("未输入回调 URL")
    return callback_url


def run_connect(client, args):
    """发起 PKCE 授权流，优先本机自动接回环回调，随后交由后端换票并加密保存。"""
    started = client.request("POST", "/admin/chatgpt/start", {})
    authorize_url = started["authorize_url"]
    redirect_uri = started["redirect_uri"]

    server = None
    done = None
    received = None
    manual = args.manual
    if not manual:
        try:
            server, done, received = wait_for_loopback_callback(redirect_uri, args.timeout)
        except OSError as err:
            print(f"无法监听本地回调地址 {redirect_uri}（{err}），切换为手动粘贴模式。", file=sys.stderr)
            manual = True

    try:
        print("\nOpenAI 授权链接：")
        print(authorize_url)
        print()
        if not args.no_browser:
            webbrowser.open(authorize_url)

        if manual:
            callback_url = prompt_manual_callback(redirect_uri)
        else:
            print(f"正在等待浏览器回调 {redirect_uri}（超时 {args.timeout} 秒，按 Ctrl+C 取消）…")
            deadline = time.monotonic() + args.timeout
            while not done.is_set():
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError(f"等待回调超过 {args.timeout} 秒，请重试")
                done.wait(timeout=min(0.5, remaining))
            callback_url = received["url"]
    finally:
        if server is not None:
            server.shutdown()
            server.server_close()

    info = client.request("POST", "/admin/chatgpt/complete", {"callback_url": callback_url}, timeout=30)
    print("连接成功。")
    print_status(info)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--url",
        default="http://127.0.0.1:8080",
        help="后端地址（如 http://127.0.0.1:8080）或管理看板域名（如 https://admin.example.com）",
    )
    parser.add_argument(
        "--api-prefix",
        default=None,
        help="覆盖接口前缀（直连后端为 ''，经看板代理为 '/api'；默认按 --url 自动判断）",
    )
    parser.add_argument(
        "--cf-client-id",
        default=os.environ.get("CF_ACCESS_CLIENT_ID", ""),
        help="Cloudflare Access Service Token Client ID（默认读取 CF_ACCESS_CLIENT_ID）",
    )
    parser.add_argument(
        "--cf-client-secret",
        default=os.environ.get("CF_ACCESS_CLIENT_SECRET", ""),
        help="Cloudflare Access Service Token Client Secret（默认读取 CF_ACCESS_CLIENT_SECRET）",
    )
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("status", help="查看当前 ChatGPT 订阅连接状态")
    connect_cmd = commands.add_parser("connect", help="通过浏览器完成 Sign in with ChatGPT 授权并连接")
    connect_cmd.add_argument("--manual", action="store_true", help="不启动本地回调监听，改为手动粘贴回调 URL")
    connect_cmd.add_argument("--no-browser", action="store_true", help="仅打印授权链接，不自动打开浏览器")
    connect_cmd.add_argument("--timeout", type=int, default=300, help="等待回调的超时秒数，默认 300")
    commands.add_parser("disconnect", help="断开 ChatGPT 订阅连接并清除已保存令牌")

    args = parser.parse_args()
    api_prefix = infer_api_prefix(args.url) if args.api_prefix is None else args.api_prefix
    if bool(args.cf_client_id) != bool(args.cf_client_secret):
        sys.exit("CF_ACCESS_CLIENT_ID 与 CF_ACCESS_CLIENT_SECRET 必须同时提供。")

    client = AdminClient(args.url, api_prefix, args.cf_client_id, args.cf_client_secret)
    if args.command == "status":
        print_status(client.request("GET", "/admin/chatgpt"))
    elif args.command == "connect":
        run_connect(client, args)
    elif args.command == "disconnect":
        client.request("DELETE", "/admin/chatgpt")
        print("已断开 ChatGPT 订阅连接。")


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        sys.exit("\n已取消。")
    except AdminAPIError as err:
        if err.status in (302, 401, 403):
            sys.exit("Cloudflare Access 鉴权未通过；请检查 CF_ACCESS_CLIENT_ID 与 CF_ACCESS_CLIENT_SECRET。")
        if err.status == 400:
            sys.exit(f"请求无效：{err.message}")
        if err.status == 502:
            sys.exit(f"向 OpenAI 换票失败：{err.message}")
        sys.exit(f"请求失败（HTTP {err.status}）：{err.message}" if err.status else err.message)
    except (TimeoutError, ValueError) as err:
        sys.exit(str(err))
