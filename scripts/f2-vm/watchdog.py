"""Lab launcher. Keep the standby console and optionally pin a closed witness session."""
import ctypes
import json
import time
from authority import external_record, fingerprint, persist
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile

if not __debug__ or os.getuid() == 0:
    raise RuntimeError('non-root test only')

# Linux PR_SET_CHILD_SUBREAPER makes this process the parent of the surviving
# standby. exec preserves that relationship, without copying controller RAM.
if ctypes.CDLL(None).prctl(36, 1, 0, 0, 0):
    raise RuntimeError('cannot adopt standby')
root = Path(tempfile.mkdtemp(dir=os.getcwd(), prefix='test-'))
os.environ['LAB_DIR'] = str(root)
reader, writer = os.pipe()
os.environ['CONSOLE'] = str(writer)
cmd = [sys.executable, '-Bu', str(Path(__file__).with_name('controller.py'))]
child = subprocess.Popen(cmd, pass_fds=(reader, writer),
                         env=dict(os.environ, STANDBY_INPUT=str(reader)))
os.close(reader)
if os.environ.get("F2_UNREAD") == "1":
    # The witness is offline before this receipt is exported. Capture it
    # outside both authority disks, before the only permitted request.
    deadline = time.monotonic() + 145
    def await_file(predicate):
        while child.poll() is None and time.monotonic() < deadline:
            if predicate():
                return
            time.sleep(.01)
        raise RuntimeError("controller exited or failed to reach crash boundary")

    await_file(lambda: (root / 'checkpoint.json').exists())
    saved = json.loads((root / 'checkpoint.json').read_text())
    record = json.loads((root / 'sealed-session.json').read_text())
    external_record(record, saved['decision'], saved['epoch'], saved['aid'])
    assert saved['host'] == child.pid
    os.environ['CHECKPOINT_PIN'] = fingerprint(saved)
    persist(root / 'watchdog.json', record)
    persist(root / 'armed.json', True)
    def observed():
        lines = (root / 'A.txt').read_text(errors='replace').splitlines()
        if 'Traceback' in ' '.join(lines):
            raise RuntimeError(('guest fault',lines[-12:]))
        return any(line.startswith('UNREAD ') and len(line.split()[-1]) == 64 for line in lines)
    await_file(observed)
    child.kill()
status = child.wait()
if status != -signal.SIGKILL or not (root / 'checkpoint.json').is_file():
    raise SystemExit('unexpected controller exit %d' % status)
print('Host controller killed', child.pid, 'restarting in', os.getpid(), flush=True)
os.set_inheritable(writer, True)
os.execv(sys.executable, cmd + ['--recover'])
