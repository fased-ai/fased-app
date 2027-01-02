"""External test observer. Neither comparison digest grants execution rights."""
import ctypes
import hashlib
import os
from pathlib import Path
import re
import signal
import subprocess as sp
import sys
import tempfile
import time

if not __debug__ or not os.getuid() or os.environ.get('F2_TOTAL_LOSS') != '1':
    raise RuntimeError('unprivileged total loss test only')
if ctypes.CDLL(None).prctl(36, 1, 0, 0, 0):
    raise RuntimeError('cannot reap test guests')
src = Path(__file__).resolve().parent
env = os.environ.copy()
for key in ('F2_UNREAD', 'CHECKPOINT_PIN', 'LAB_DIR', 'STANDBY_INPUT', 'CONSOLE'):
    env.pop(key, None)


def observe(host):
    deadline = time.monotonic() + 150
    while host.poll() is None and time.monotonic() < deadline:
        time.sleep(.03)
        for log in Path.cwd().glob('test-*/A.txt'):
            lines = log.read_text(errors='replace')
            if 'Traceback' in lines:
                raise RuntimeError(lines[-800:])
            if re.search('^UNREAD [0-9a-f]{64}$', lines, re.M):
                values = re.findall('^(BASE|UNREAD) ([0-9a-f]{64})$', lines, re.M)
                assert [k for k, _ in values] == ['BASE', 'UNREAD']
                return log.parent, [v for _, v in values]
    raise RuntimeError('missed unacknowledged close')


def power_cut():
    host = sp.Popen([sys.executable, '-Bu', src / 'watchdog.py'],
                    env=env, start_new_session=True)
    try:
        result = observe(host)
    finally:
        # The session leader remains our child until wait. Never signal the
        # invoking shell or a process group read from a checkpoint.
        if host.returncode is None:
            assert os.getpgid(host.pid) == os.getsid(host.pid) == host.pid
            os.killpg(host.pid, signal.SIGKILL)
        statuses = [host.wait(timeout=8)]
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            try:
                pid, status = os.waitpid(-1, os.WNOHANG)
            except ChildProcessError:
                break
            if pid:
                statuses.append(os.waitstatus_to_exitcode(status))
            else:
                time.sleep(.03)
        else:
            raise RuntimeError('test host still running')
    assert statuses == [-signal.SIGKILL] * 6, statuses
    print('Entire test session lost: watchdog, controller, storage and three guests')
    return result


def inspect(image):
    args = ['qemu-system-x86_64', '-nodefaults', '-display', 'none', '-no-reboot',
            '-machine', 'pc,accel=kvm', '-cpu', 'host', '-m', '512', '-nic', 'none',
            '-kernel', env['GUEST_KERNEL'], '-initrd', 'salvage-initrd',
            '-append', 'console=ttyS0 quiet panic=1 node=4', '-serial', 'stdio',
            '-drive', f'file={image},format=raw,if=virtio,snapshot=on']
    log = image.with_suffix('.txt')
    with log.open('xb') as output:
        guest = sp.Popen(args, stdin=sp.PIPE, stdout=output, stderr=sp.STDOUT)
        try:
            deadline = time.monotonic() + 35
            while guest.poll() is None and time.monotonic() < deadline:
                time.sleep(.1)
                match = re.search('^HELD ([0-9a-f-]{36}) ([0-9a-f]{64}) ([0-9a-f]{64})$',
                                  log.read_text(errors='replace'), re.M)
                if match:
                    return match.groups()
            raise RuntimeError(log.read_text(errors='replace')[-900:])
        finally:
            guest.terminate()
            guest.wait(timeout=8)
            guest.stdin.close()


def digest(image):
    with image.open('rb') as f:
        return hashlib.file_digest(f, 'sha256').hexdigest()


# Present only surviving data disks in fresh roots. Neither the witness
# media nor the previous controller directory participates in recovery.
lost, expected = power_cut()
other = Path(env['REPLICA_DIR'])
roots = [Path(tempfile.mkdtemp(dir=p)) for p in (Path.cwd(), other)]
images = [path.rename(root / path.name) for path, root in
          zip((lost / 'A.raw', other / 'B.raw'), roots)]
before = list(map(digest, images))
cold = dict(env, LAB_DIR=str(roots[0]), REPLICA_DIR=str(roots[1]))
for args, code, reason in [(['--recover'], 42, 'HOLD missing or incomplete control checkpoint'),
                           ([], 1, 'FileExistsError: fresh lab requires empty directories')]:
    result = sp.run([sys.executable, '-Bu', src / 'controller.py', *args],
                    env=cold, capture_output=True, text=True, timeout=8)
    assert result.returncode == code and reason in result.stdout + result.stderr, result
    assert set(roots[0].iterdir()) == {images[0], roots[0] / 'host.lock'}
    assert set(roots[1].iterdir()) == {images[1]}
    print(reason)
boots = set()
for image in images:
    boot, base, close = inspect(image)
    assert boot not in boots and [base, close] == expected
    boots.add(boot)
    print('HELD', image.name, boot, base, close)
assert before == list(map(digest, images))
print('PASS unchanged source images, matching stopped ledgers, pending close retained, no promotion')
