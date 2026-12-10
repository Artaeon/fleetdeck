"""Exercise the actual CLI and rclone crypt using disposable local data only."""
import os
from pathlib import Path
import secrets
import shutil
import subprocess as sp
import tempfile

os.umask(0o077)
binary = str(Path(os.environ["FLEETDECK_BINARY"]).resolve())
rclone = shutil.which("rclone")
if not rclone:
    raise SystemExit("rclone required")

with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    project = root / "project"
    for d in ("project", "control", "cipher"):
        (root / d).mkdir()
    env = dict(HOME=tmp, PATH=os.environ["PATH"], RCLONE_CONFIG=str(root / "rclone.conf"),
               DOCKER_HOST="unix://" + tmp + "/absent.sock", TMPDIR=tmp)
    def run(*args, fail=None, stdin=None):
        p = sp.run(args, cwd=tmp, env=env, input=stdin, text=True,
                   stdout=sp.PIPE, stderr=sp.STDOUT, timeout=90)
        if fail is None and p.returncode:
            raise RuntimeError("unexpected failure in " + Path(args[0]).name)
        if fail is not None and (not p.returncode or fail not in p.stdout):
            raise RuntimeError("expected refusal missing " + fail)
        return p.stdout

    password = run(rclone, "obscure", "-", stdin=secrets.token_urlsafe(32)).strip()
    (root / "rclone.conf").write_text(f"[vault]\ntype = crypt\nremote = {root}/cipher\npassword = {password}\n")
    (root / "config.toml").write_text(f"""[server]
base_path = "{root}/control"
[backup]
base_path = "{root}/backups"
max_manual_backups = 8
[backup.remote]
driver = "rclone"
target = "vault:copies"
auto_push = true
[audit]
enabled = false
""")
    def cli(*args, **kw):
        return run(binary, "--config", str(root / "config.toml"), *args, **kw)

    marker = secrets.token_hex(18)
    (project / "docker-compose.yml").write_text("services: {}\n# " + marker + "\n")
    cli("import", "example", "--path", str(project), "--domain", "example.invalid")
    folders = root / "backups" / "example"
    cli("backup", "create", "example", "--skip-db", "--skip-volumes")
    old, = folders.iterdir()
    initial = set((root / "cipher").rglob("*"))
    cli("backup", "create", "example", "--skip-db", "--skip-volumes")
    latest, = set(folders.iterdir()) - {old}
    cli("backup", "audit", "--verify")
    fresh = [x for x in set((root / "cipher").rglob("*")) - initial if x.is_file()]
    if not fresh or any(marker.encode() in x.read_bytes() or "manifest.json" in str(x) for x in fresh):
        raise RuntimeError("encrypted copy missing or plaintext exposed")
    run(rclone, "copy", "vault:copies/" + latest.name, str(root / "recovered"))
    def contents(p):
        return {f.relative_to(p): f.read_bytes() for f in p.rglob("*") if f.is_file()}
    if contents(latest) != contents(root / "recovered"):
        raise RuntimeError("offsite round trip mismatch")
    src = fresh[0]
    original = src.read_bytes()
    src.write_bytes(original[:-1] + bytes([original[-1] ^ 1]))
    cli("backup", "delete", "example", old.name, "--force", fail="keeping older backups")
    if not old.exists():
        raise RuntimeError("lost old copy after corruption")
    src.write_bytes(original)
    cli("backup", "delete", "example", old.name, "--force")
    cli("backup", "delete", "example", latest.name, "--force", fail="last backup")
    if old.exists() or not latest.exists():
        raise RuntimeError("wrong retained generation")
    print("Encrypted round trip, same-size corruption refusal, retry and last-copy protection passed.")
