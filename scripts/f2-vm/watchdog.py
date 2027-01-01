"""Lab launcher. Retain only the standby console pipe across controller death."""
import ctypes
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
status = child.wait()
if status != -signal.SIGKILL or not (root / 'checkpoint.json').is_file():
    raise SystemExit('unexpected controller exit %d' % status)
print('Host controller killed', child.pid, 'restarting in', os.getpid(), flush=True)
os.set_inheritable(writer, True)
os.execv(sys.executable, cmd + ['--recover'])
