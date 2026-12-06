"""从本机 postgres 容器提取开发连接串并安全写入 .env，不输出密码。"""

import json
import os
from pathlib import Path
import subprocess
from urllib.parse import quote

root = Path(__file__).resolve().parents[1]
info = json.loads(subprocess.check_output(["podman", "inspect", "postgres"], text=True))[0]
env = dict(entry.split("=", 1) for entry in info["Config"]["Env"] if "=" in entry)
user = env["POSTGRES_USER"]
password = env["POSTGRES_PASSWORD"]
target = root / ".env"
url = f"postgres://{quote(user, safe='')}:{quote(password, safe='')}@127.0.0.1:5432/quick_game_dev?sslmode=disable"
lines = target.read_text().splitlines() if target.exists() else []
lines = [line for line in lines if line.split("=", 1)[0].strip() not in {"GAME_DATABASE_URL", "GAME_DATABASE_URL_FILE"}]
lines.append(f"GAME_DATABASE_URL={url}")
fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
os.fchmod(fd, 0o600)
with os.fdopen(fd, "w") as output:
    output.write("\n".join(lines) + "\n")
print("本机数据库连接串已写入 .env（权限 0600），未输出凭据")
