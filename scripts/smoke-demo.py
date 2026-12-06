"""经真实 TCP 连接验证内存示例，并在结束时关闭临时服务。"""
import json
import os
from pathlib import Path
import re
import secrets
import signal
import subprocess
import tempfile
import time
from urllib.request import ProxyHandler, build_opener


ROOT = Path(__file__).resolve().parents[1]


def wait_for_server(server, log):
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline and server.poll() is None:
        for line in log.read_text(encoding="utf-8").splitlines():
            try:
                record = json.loads(line)
            except json.JSONDecodeError:
                continue
            if record.get("tcp") and record.get("admin_http"):
                return record["tcp"], record["admin_http"]
        time.sleep(0.05)
    raise RuntimeError("示例服务未就绪")


def main():
    env = {key: value for key, value in os.environ.items() if not key.startswith("GAME_")}
    env.update(
        GAME_AUTH_KEY=secrets.token_hex(32),
        GAME_TCP_ADDR="127.0.0.1:0",
        GAME_HTTP_ADDR="127.0.0.1:0",
    )
    with tempfile.TemporaryDirectory(prefix="quickgame-smoke-") as directory:
        log = Path(directory) / "server.log"
        with log.open("wb") as output:
            server = subprocess.Popen(
                [ROOT / "bin/server"], cwd=directory, env=env,
                stdout=output, stderr=subprocess.STDOUT,
            )
        try:
            tcp, admin = wait_for_server(server, log)
            opener = build_opener(ProxyHandler({}))
            with opener.open(f"http://{admin}/readyz", timeout=5) as response:
                if response.status != 200:
                    raise RuntimeError(f"/readyz 返回 HTTP {response.status}")
            client = subprocess.run(
                [ROOT / "bin/client", "-addr", tcp, "-test-player", "42", "-delta", "7"],
                cwd=directory, env=env, capture_output=True, text=True, timeout=15, check=True,
            )
            print(client.stdout, end="")
            if not re.search(r"^1001002:\s*value:7\s*$", client.stdout, re.MULTILINE):
                raise RuntimeError("计数器没有读回 7")
        except subprocess.CalledProcessError as error:
            print(error.stdout, end="")
            print(error.stderr, end="")
            raise
        finally:
            if server.poll() is None:
                server.terminate()
            try:
                status = server.wait(timeout=10)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait()
                raise
            if status != 0:
                print(log.read_text(encoding="utf-8"), end="")
        if status != 0:
            raise RuntimeError(f"服务退出码为 {status}")
    print("示例验收通过，临时服务已退出")


def stop_on_signal(number, _frame):
    raise SystemExit(128 + number)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, stop_on_signal)
    main()
