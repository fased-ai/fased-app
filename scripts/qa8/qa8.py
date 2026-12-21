#!/usr/bin/env python3
"""Private QA8 client. Never install in an existing Fased data directory."""
import argparse
import contextlib
import fcntl
import hashlib
import os
from pathlib import Path
import re
import shutil
import signal
import sys
import subprocess
import tempfile
import time
import http.client
import json

ROOT = Path(__file__).resolve().parent
GENESIS = re.compile(r"[1-9A-HJ-NP-Za-km-z]{32,44}")
FILES = ("qa8.py", "fased-qa8", "README.md", "LICENSE", "NOTICE")
PORT = 17338


def verify():
    hashes = (ROOT / "SHA256SUMS").read_text().splitlines()
    if len(hashes) != len(FILES):
        raise SystemExit("Invalid QA8 manifest")
    for name, line in zip(FILES, hashes):
        item = ROOT / name
        if item.is_symlink() or line != hashlib.sha256(item.read_bytes()).hexdigest() + "  " + name:
            raise SystemExit("QA8 file failed verification: " + name)


def install(target, genesis):
    if not GENESIS.fullmatch(genesis):
        raise SystemExit("Supply the private validator genesis from the operator")
    target.mkdir(mode=0o700, exist_ok=False)
    for name in (*FILES, "SHA256SUMS"):
        shutil.copyfile(ROOT / name, target / name)
        (target / name).chmod(0o500 if name in ("qa8.py", "fased-qa8") else 0o400)
    for role in ("client", "signer"):
        (target / role).mkdir(mode=0o700)
    (target / "genesis").write_text(genesis)
    (target / "genesis").chmod(0o400)
    print("Installed private QA8 pair in", target)


def stop(p):
    if p.poll() is None:
        p.terminate()
        try:
            p.wait(timeout=5)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait(timeout=5)


def wait_for(test, processes, timeout=20):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if any(p.poll() is not None for p in processes):
            raise SystemExit("QA8 child exited during startup")
        try:
            if test():
                return
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(0.1)
    raise SystemExit("QA8 readiness deadline exceeded")


def health():
    conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=2)
    try:
        conn.request("GET", "/api/v1/health")
        resp = conn.getresponse()
        if resp.status != 200:
            return False
        obj = json.loads(resp.read(16384))
        return obj.get("status") == "ok" and "-qa8+" in obj.get("version", "")
    finally:
        conn.close()


def launch(mode, slot):
    for path in (ROOT, ROOT/"client", ROOT/"signer", ROOT/"genesis"):
        if path.is_symlink() or path.stat().st_uid != os.getuid() or path.stat().st_mode & 0o077:
            raise SystemExit("QA8 files must belong to a private, separate installation")
    if (ROOT / "client").samefile(ROOT / "signer"):
        raise SystemExit("Signer and client require distinct storage")
    lock = (ROOT / "lock").open("a")
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    with contextlib.ExitStack() as cleanup:
        base = Path(cleanup.enter_context(tempfile.TemporaryDirectory(prefix="qa8-", dir="/tmp")))
        (base / "ipc").mkdir(mode=0o700)
        procs = []

        def spawn(cmd):
            p = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                 env={"PATH": "/usr/bin:/bin", "LANG": "C"})
            cleanup.callback(stop, p)
            procs.append(p)
            return p

        def namespace(role):
            # No host network, session bus, home directory or other role's store.
            cmd = ["/usr/bin/bwrap", "--unshare-all", "--die-with-parent", "--new-session",
                   "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
                   "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
                   "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
                   "--setenv", "HOME", "/state", "--setenv", "GOMAXPROCS", "4",
                   "--ro-bind", str(ROOT/"genesis"), "/qa8/genesis",
                   "--ro-bind", str(ROOT/"fased-qa8"), "/qa8/fased-qa8",
                   "--ro-bind", str(base/"rpc"), "/qa8/rpc",
                   "--bind", str(ROOT/role), "/state",
                   "--bind" if role == "signer" else "--ro-bind", str(base/"ipc"), "/ipc",
                   "--chdir", "/state"]
            script = "set -eu; socat TCP4-LISTEN:27891,bind=127.0.0.1,reuseaddr,fork UNIX-CONNECT:/qa8/rpc & "
            if role == "client":
                (base/"web").mkdir(mode=0o700)
                cmd += ["--bind", str(base/"web"), "/web"]
                script += "socat UNIX-LISTEN:/web/ui,fork TCP4:127.0.0.1:17338,retry=12,interval=0.1 & "
            script += 'exec /qa8/fased-qa8 "$1" "$2"'
            return spawn(cmd + ["/bin/sh", "-c", script, "qa8", role, str(slot)])

        spawn(["/usr/bin/socat", "UNIX-LISTEN:"+str(base/"rpc")+",fork",
               "TCP4:127.0.0.1:27891,connect-timeout=3"])
        wait_for(lambda: (base/"rpc").is_socket(), procs)
        namespace("signer")
        wait_for(lambda: (base/"ipc/owner.sock").is_socket() and (base/"ipc/app.sock").is_socket(), procs)
        namespace("client")
        wait_for(lambda: (base/"web/ui").is_socket(), procs)
        spawn(["/usr/bin/socat", "TCP4-LISTEN:17338,bind=127.0.0.1,reuseaddr,fork",
               "UNIX-CONNECT:"+str(base/"web/ui")])
        wait_for(health, procs)
        conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=3)
        try:
            conn.request("GET", "/")
            resp = conn.getresponse()
            if resp.status != 200 or b"PRIVATE QA8" not in resp.read(32768):
                raise SystemExit("Missing private QA8 client marker")
        finally:
            conn.close()
        if any(p.poll() is not None for p in procs):
            raise SystemExit("QA8 child exited before readiness")
        print("QA8 ready. Private validator only. Use synthetic wallets only. http://127.0.0.1:17338/#mine", flush=True)
        if mode == "serve":
            while all(p.poll() is None for p in procs):
                time.sleep(0.5)
            raise SystemExit("QA8 child exited, stopping pair")


def main():
    os.umask(0o077)
    if os.geteuid() == 0:
        raise SystemExit("Run QA8 as an unprivileged Linux user")
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="mode", required=True)
    init = sub.add_parser("install")
    init.add_argument("target", type=Path)
    init.add_argument("--genesis", required=True)
    for name in ("check", "serve"):
        sub.add_parser(name).add_argument("--round", type=int, required=True)
    args = parser.parse_args()
    verify()
    if args.mode == "install":
        install(args.target, args.genesis)
    else:
        signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
        launch(args.mode, args.round)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
