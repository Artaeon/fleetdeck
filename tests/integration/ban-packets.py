"""Disposable Linux CI only. Verify real packets in a fresh network namespace."""
import os
from pathlib import Path
import shutil
import socket
import subprocess as sp
import tempfile
import time
from contextlib import ExitStack

if os.geteuid() != 0 or os.path.samefile("/proc/self/ns/net", "/proc/1/ns/net"):
    raise SystemExit("requires an isolated root network namespace")
if {name for _, name in socket.if_nameindex()} != {"lo"}:
    raise SystemExit("expected only a fresh loopback interface")
os.umask(0o077)
sp.run(["ip", "link", "set", "lo", "up"], check=True)
families = [
    (socket.AF_INET, "192.0.2.1", "192.0.2.2", "192.0.2.3"),
    (socket.AF_INET6, "2001:db8::1", "2001:db8::2", "2001:db8::3"),
]
protected, unrelated = 22022, 22023


def reaches(family, src, dst, port):
    with socket.socket(family) as sock:
        sock.settimeout(0.35)
        sock.bind((src, 0))
        result = sock.connect_ex((dst, port))
        if not result:
            return True
        import errno
        if result not in {errno.ECONNREFUSED, errno.ETIMEDOUT, errno.EAGAIN,
                          errno.EPERM, errno.EACCES, errno.EHOSTUNREACH}:
            raise OSError(result, os.strerror(result))
        return False


def verify(blocked):
    for family, dst, source, owner in families:
        if reaches(family, source, dst, protected) == blocked:
            return False
        if not reaches(family, owner, dst, protected) or not reaches(family, source, dst, unrelated):
            raise RuntimeError("an unrelated path was blocked")
    return True


def wait_for(blocked):
    for _ in range(25):
        if verify(blocked):
            return
        time.sleep(0.2)
    raise RuntimeError("packet results did not match the jail state")


with tempfile.TemporaryDirectory() as tmp, ExitStack() as stack:
    root = Path(tmp)
    for family, *addresses in families:
        for ip in addresses:
            prefix = "/32" if family == socket.AF_INET else "/128"
            args = ["nodad"] if family == socket.AF_INET6 else []
            sp.run(["ip", "addr", "add", ip + prefix, "dev", "lo", *args], check=True)
        for port in (protected, unrelated):
            listener = stack.enter_context(socket.socket(family))
            listener.bind((addresses[0], port))
            listener.listen(128)
    conf = root / "conf"
    shutil.copytree("/etc/fail2ban", conf)
    shutil.rmtree(conf / "jail.d", ignore_errors=True)
    (conf / "jail.d").mkdir()
    (conf / "jail.local").unlink(missing_ok=True)
    log = root / "auth.log"
    log.touch()
    (conf / "fail2ban.local").write_text(f"[Definition]\nlogtarget = {root}/log\ndbfile = None\nallowipv6 = yes\n")
    example = Path("deploy/security/sshd-fail2ban.local.example").read_text()
    (conf / "jail.d/10-access.local").write_text(example)
    (conf / "jail.d/99-packet-test.local").write_text(f"""[sshd]
backend = polling
logpath = {log}
port = {protected}
ignoreself = false
banaction = nftables-multiport
action = %(action_)s
bantime.increment = false
""")

    def client(*args):
        return sp.run(["fail2ban-client", "-c", conf, "-s", root / "f.sock",
                       "-p", root / "f.pid", *args], check=True, timeout=20)

    wait_for(False)
    client("-t")
    client("start")
    try:
        # Threshold and automatic expiry are covered with real journal-shaped
        # records in host-controls.sh. Here exercise the actual firewall action.
        for _, _, source, _ in families:
            client("set", "sshd", "banip", source)
        wait_for(True)
        for _, _, source, _ in families:
            client("set", "sshd", "unbanip", source)
        wait_for(False)
    finally:
        client("stop")
print("IPv4 and IPv6 packets blocked and restored. Independent access and unrelated ports remained usable.")
