import socket, os, json, time, subprocess as sp, threading, tempfile
import concurrent.futures, select
import hashlib, shutil, stat
from pathlib import Path
import fcntl, signal, struct, sys
from authority import EMPTY, external_record, fingerprint, persist
if not __debug__ or os.getuid() == 0:
    raise RuntimeError('requires assertions and an unprivileged host user')
os.umask(0o077)
d = Path(os.environ['LAB_DIR'])
guard = (d / 'host.lock').open('a')
fcntl.flock(guard, fcntl.LOCK_EX | fcntl.LOCK_NB)
unread = os.environ.get('F2_UNREAD') == '1'
if sys.argv[1:] not in ([], ['--recover']):
    raise SystemExit('unknown launch mode')
recovering = sys.argv[1:] == ['--recover']
checkpoint = d / 'checkpoint.json'
other = Path(os.environ['REPLICA_DIR'])
disks = [d / 'A.raw', other / 'B.raw']
if recovering:
    if not checkpoint.is_file() or checkpoint.is_symlink() or checkpoint.with_suffix('.next').exists():
        print('HOLD missing or incomplete control checkpoint. No executor admitted.')
        raise SystemExit(42)
else:
    # Never interpret lost control state as permission to format a new pair.
    for root in (d, other):
        for entry in root.iterdir():
            if entry != d / 'host.lock':
                raise FileExistsError('fresh lab requires empty directories')
    with disks[0].open('xb') as primary, disks[1].open('xb') as mirror:
        primary.truncate(256 * 1024 ** 2)
        sp.run(['mkfs.ext4', '-q', '-E', 'root_owner=1000:1000', '-F', disks[0]], check=True)
        with disks[0].open('rb') as source:
            shutil.copyfileobj(source, mirror)
assert d.stat().st_dev != other.stat().st_dev
print('separate filesystems', [d.stat().st_dev, other.stat().st_dev])

class Witness:
    """Point-to-point virtual serial channel. No network or Paper volume."""

    def __init__(self):
        self.images = [p / 'authority.raw' for p in (d, other)]
        if not recovering:
            seed = d / 'seed'
            seed.mkdir()
            (seed / 'authority.json').write_text(json.dumps(EMPTY))
            for image in self.images:
                self.format(image, seed)
        self.boots = set()
        self.state = EMPTY
        self.expected = fingerprint(EMPTY)
        self.vm = None

    @staticmethod
    def format(image, seed=None):
        with image.open('xb') as f:
            f.truncate(32 * 1024**2)
        args = ['mkfs.ext4', '-q', '-F', '-E', 'root_owner=1000:1000']
        if seed:
            args += ['-d', seed]
        sp.run(args + [image], check=True)

    def start(self):
        assert self.vm is None or self.vm.p.poll() is not None
        missing = [i for i, disk in enumerate(self.images) if not disk.exists()]
        if len(missing) > 1:
            raise RuntimeError('no surviving authority')
        if missing:
            self.format(self.images[missing[0]])
        self.vm = VM(3, 'C%d' % len(self.boots), self.images,
                     missing[0] if missing else -1)
        boot, *record = self.vm.wait('WITNESS')
        self.state = [int(record[0]), *record[1:]]
        assert boot not in self.boots and fingerprint(self.state) == self.expected
        if missing:
            print('Recovered authority disk', missing[0], 'epoch', self.state[0])
        self.boots.add(boot)
        self.seq = 0

    def rebuild_pair(self, record, epoch, boot):
        if self.vm is not None or any(os.path.lexists(p) for p in self.images):
            raise RuntimeError('dual recovery requires two absent volumes')
        state = external_record(record, self.expected, epoch, boot)
        seed = d / 'verified-seed'
        seed.mkdir()
        persist(seed / 'authority.json', state)
        for image in self.images:
            self.format(image, seed)
        self.start()
        assert self.state == state
        print('Both authority images rebuilt, prior grant retained')

    def ensure(self):
        # Restart only on confirmed exit, never on silence or an ambiguous RPC.
        if self.vm is None or self.vm.p.poll() is not None:
            self.start()

    def ask(self, op, epoch, owner, peer, left, right):
        self.ensure()
        self.vm.send(json.dumps([op, epoch, owner, peer, left, right]))
        self.seq += 1
        result, n, *fields = self.vm.wait('REPLY', self.seq, 6)
        self.state = [int(n), *fields]
        self.expected = fingerprint(self.state)
        return result


def disk_hash(path):
    st = path.lstat()
    if not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_size != 256 * 1024 ** 2:
        raise ValueError('invalid volume')
    with path.open('rb') as f:
        os.fsync(f.fileno())
        return hashlib.file_digest(f, 'sha256').hexdigest()


def rebuild(paths, witness):
    """Rebuild only a missing volume at an already witnessed cold boundary."""
    observed = [disk_hash(p) if p.exists() else '-' for p in paths]
    epoch, phase, slot, boot, digest = witness.state
    if witness.ask('repair', epoch, boot, slot, *observed) != 'REPAIR':
        raise PermissionError('no verified source')
    index = observed.index('-')
    target = paths[index]
    temp = target.with_suffix('.rebuilding')
    with paths[1 - index].open('rb') as source, temp.open('xb') as out:
        shutil.copyfileobj(source, out)
        out.flush()
        os.fsync(out.fileno())
    if disk_hash(temp) != digest:
        raise ValueError('changed during rebuild')
    os.link(temp, target)
    temp.unlink()
    fd = os.open(target.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)
    assert compare(paths) == digest
    print('REBUILT from pinned healthy replica')


def compare(paths):
    hashes = [disk_hash(path) for path in paths]
    if paths[0].stat().st_dev == paths[1].stat().st_dev:
        raise ValueError('replicas share a filesystem')
    if hashes[0] != hashes[1]:
        raise ValueError('divergent replicas')
    print('matched disks', hashes[0][:16])
    return hashes[0]

def failure_controls():
    files = [d / 'faultA', other / 'faultB']
    for f in files:
        with f.open('xb') as out:
            out.truncate(256 * 1024 ** 2)
    opts = 'driver=quorum,vote-threshold=2,read-pattern=fifo,children.0.driver=file,children.0.filename=' + str(files[0]) + ',children.1.driver=blkdebug,children.1.image.driver=file,children.1.image.filename=' + str(files[1]) + ',children.1.inject-error.0.event=none,children.1.inject-error.0.errno=5,children.1.inject-error.0.immediately=on,children.1.inject-error.0.iotype=write'
    r = sp.run(['qemu-io', '--image-opts', opts, '-c', 'write -P 0x75 0 4096'], capture_output=True, timeout=8)
    assert r.returncode and b'Input/output error' in r.stdout + r.stderr
    for i, path in enumerate(files):
        with path.open('rb') as src:
            assert src.read(4096) == bytes([0 if i else 117]) * 4096
    for pair, error in [(files, ValueError), ([files[0], other / 'missing'], FileNotFoundError)]:
        probe = Fence(pair)
        try:
            probe.prepare(None)
        except error:
            assert probe.epoch == 0 and probe.server is None
        else:
            raise AssertionError('unverified storage allowed')
    print('EIO, divergent and missing replicas refused')

class Fence:
    """Lab-only storage actuator for decisions from C. A lost heartbeat never transfers ownership.
    Each private export holds both file locks. Its listener is unlinked
    after one connection. Read the local image first, require both writes.
    """

    def __init__(self, volumes):
        self.volumes = volumes
        self.owner = self.server = None
        self.epoch = 0

    def retire(self):
        if self.owner and self.owner.p.poll() is None:
            raise PermissionError('old VM still alive')
        if self.server:
            assert self.server.poll() is None
            self.server.terminate()
            assert self.server.wait(timeout=8) == 0
            self.server = None
        self.owner = None

    def prepare(self, vm):
        old = self.owner
        self.retire()
        expected = compare(self.volumes)
        operation = 'initialize' if old is None else 'fenced'
        owner = '-' if old is None else old.boot
        if witness.ask(operation, self.epoch, owner, vm.boot, expected, expected) != 'PREPARED':
            raise PermissionError('authority refused handoff')
        self.epoch += 1
        assert witness.state == [self.epoch, 'prepared', vm.slot, vm.boot, expected]

    def grant(self, vm):
        volumes = self.volumes
        assert self.owner is None and self.server is None
        witness.ensure()
        if witness.state[:4] != [self.epoch, 'prepared', vm.slot, vm.boot]:
            raise PermissionError('no pending grant for this boot')
        try:
            expected = compare(volumes)
        except FileNotFoundError:
            rebuild(volumes, witness)
            expected = compare(volumes)
        if witness.state[-1] != expected:
            raise PermissionError('replicas do not match the decision')
        path = d / ('grant-%d.sock' % self.epoch)
        args = ['qemu-storage-daemon']
        for i, file in enumerate(volumes if vm.label != 'B' else volumes[::-1]):
            args += ['--blockdev', 'driver=file,node-name=d%d,filename=%s,locking=on' % (i, file)]
        args += ['--blockdev', 'driver=quorum,node-name=pair,children.0=d0,children.1=d1,vote-threshold=2,read-pattern=fifo', '--nbd-server', 'addr.type=unix,addr.path=%s,max-connections=1' % path, '--export', 'nbd,id=paper,node-name=pair,name=volume,writable=on']
        self.server = sp.Popen(args)
        self.owner = vm
        for i in range(300):
            assert self.server.poll() is None
            if path.exists():
                break
            time.sleep(0.01)
        assert path.is_socket()
        assert compare(volumes) == expected
        request = ('activate', self.epoch, vm.boot, vm.slot, expected, expected)
        if witness.ask(*request) != 'GRANT':
            raise PermissionError('no authority grant')
        assert witness.state == [self.epoch, 'active', vm.slot, vm.boot, expected]
        assert witness.ask(*request) == 'DENY'
        vm.call('blockdev-add', {'driver': 'nbd', 'server': {'type': 'unix', 'path': str(path)}, 'export': 'volume', 'node-name': 'volume'})
        path.unlink()
        vm.call('device_add', {'driver': 'virtio-blk-pci', 'drive': 'volume', 'id': 'paper'})
        print('grant', self.epoch, vm.label, 'local first, both writes required')

    def refuse(self, vm):
        epoch = self.epoch
        try:
            self.prepare(vm)
        except PermissionError as e:
            assert str(e) == 'old VM still alive'
        else:
            raise AssertionError('overlap')
        assert self.epoch == epoch
        # Opening a node is insufficient. Demand a writable device attachment.
        for i, file in enumerate(self.volumes):
            name = 'contender%d' % i
            vm.call('blockdev-add', {'driver': 'file', 'filename': str(file), 'node-name': name, 'locking': 'on', 'auto-read-only': False})
            vm.call('device_add', {'driver': 'virtio-blk-pci', 'drive': name, 'id': 'denied%d' % i}, True)
            vm.call('blockdev-del', {'node-name': name})
        assert self.server.poll() is None
        print('blocked by witness and both disks')
if not recovering:
    failure_controls()
fence = Fence(disks)
hosts = []
clock = time.monotonic

class Adopted:
    """Only the exact children of the lab subreaper are eligible."""
    def __init__(self, pid, standby=False):
        self.pid = pid
        self.status = None
        if standby:
            self.stdin = os.fdopen(int(os.environ['CONSOLE']), 'wb', buffering=0)
        children = Path('/proc/thread-self/children').read_text().split()
        assert str(pid) in children
        self.fd = os.pidfd_open(pid)
        assert self.poll() is None

    def poll(self):
        if self.status is None:
            child, status = os.waitpid(self.pid, os.WNOHANG)
            if child:
                self.status = os.waitstatus_to_exitcode(status)
        return self.status

    def terminate(self):
        signal.pidfd_send_signal(self.fd, signal.SIGTERM)

    def kill(self):
        signal.pidfd_send_signal(self.fd, signal.SIGKILL)

    def wait(self, timeout):
        if not select.select([self.fd], [], [], timeout)[0]:
            raise TimeoutError('standby still alive')
        return self.poll()


class VM:

    def __init__(self, n, label, witness_disks=None, replacement=-1):
        self.slot = label[0]
        self.label = label
        q = str(d / (label + '.qmp'))
        self.log = d / (label + '.txt')
        net = 'stream,id=nic,addr.type=unix,addr.path=' + str(d / 'lan') + ',server=' + ('on' if n == 2 else 'off')
        args = ['qemu-system-x86_64', '-nodefaults', '-display', 'none', '-no-reboot', '-machine', 'pc,accel=kvm', '-cpu', 'host', '-smp', '2', '-m', '1152', '-kernel', os.environ['GUEST_KERNEL'], '-initrd', 'initrd', '-append', 'console=ttyS0 quiet panic=1 node=' + str(n) + ' net.ifnames=0', '-qmp', 'unix:' + q + ',server=on,wait=off', '-serial', 'stdio', '-netdev', net, '-device', 'virtio-net-pci,netdev=nic,id=lan,mac=52:54:00:12:23:0' + str(n)]
        if witness_disks is not None:
            args = args[:args.index('-netdev')] + ['-nic', 'none']
            args[args.index('-append') + 1] += (
                ' expected=%s replace_disk=%d' % (witness.expected, replacement))
            for disk in witness_disks:
                args += ['-drive', 'file=%s,if=virtio,format=raw,cache=writethrough' % disk]
            args[args.index('initrd')] = 'witness-initrd'
        standby = label == 'B'
        stream = int(os.environ['STANDBY_INPUT']) if standby else sp.PIPE
        self.p = sp.Popen(args, stdin=stream, stdout=self.log.open('wb'), stderr=sp.STDOUT)
        if standby:
            os.close(stream)
            self.p.stdin = os.fdopen(int(os.environ['CONSOLE']), 'wb', buffering=0)
        self.connect(q)

    @classmethod
    def adopt(cls, pid, boot, label="B"):
        vm = cls.__new__(cls)
        vm.label = vm.slot = label
        vm.boot = boot
        vm.log = d / (label + '.txt')
        vm.p = Adopted(pid, label == "B")
        vm.connect(str(d / (label + '.qmp')))
        assert vm.wait('BOOT')[1] == boot
        return vm

    def connect(self, q):
        hosts.append(self)
        self.s = socket.socket(socket.AF_UNIX)
        self.s.settimeout(6)
        for _ in range(240):
            try:
                self.s.connect(q)
                break
            except OSError:
                self.live()
                time.sleep(0.025)
        pid, uid, _ = struct.unpack('3i', self.s.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        assert pid == self.p.pid and uid == os.getuid()
        self.f = self.s.makefile('rb')
        assert 'QMP' in json.loads(self.f.readline())
        self.call('qmp_capabilities')

    def live(self):
        assert self.p.poll() == None, self.label + ' exited'

    def call(self, name, kw={}, refuse=False):
        self.s.sendall(json.dumps({'execute': name, 'arguments': kw}).encode() + b'\n')
        while True:
            r = json.loads(self.f.readline())
            if 'event' not in r:
                break
        if refuse:
            assert 'error' in r and 'lock' in r['error']['desc'].lower(), r
            print(self.label, 'EXCLUDED by disk lock', flush=True)
        else:
            assert 'return' in r, r

    def attach(self, refuse=False):
        if refuse:
            fence.refuse(self)
        else:
            fence.prepare(self)
            fence.grant(self)

    def link(self, on):
        self.call('set_link', {'name': 'lan', 'up': on})

    def wait(self, token, n=1, limit=35):
        end = clock() + limit
        while clock() < end:
            data = self.log.read_text(errors='replace')
            hits = [l for l in data.split('\n')[:-1] if l.startswith(token)]
            if len(hits) >= n:
                print(self.label, hits[n - 1], flush=True)
                return hits[n - 1].split()[1:]
            self.live()
            if 'Traceback' in data or 'Kernel panic' in data:
                time.sleep(0.25)
                break
            time.sleep(0.025)
        raise Exception((self.label, token))

    def send(self, x):
        self.p.stdin.write((x + '\n').encode())
        self.p.stdin.flush()

    def crash(self):
        self.p.kill()
        self.p.wait(timeout=5)

    def quit(self):
        self.call('quit')
        self.p.wait(timeout=6)
witness = Witness()


def interrupt():
    witness.start()
    b = VM(2, 'B')
    a = VM(1, 'A')
    aid = a.wait('BOOT')[1]
    bid = b.wait('BOOT')[1]
    assert aid != bid and a.wait('LINK UP')[1] == bid and (b.wait('LINK UP')[1] == aid)
    a.boot, b.boot = aid, bid
    assert witness.boots.isdisjoint([aid, bid])
    a.attach()
    stale = witness.state[-1]
    base = a.wait('BASE')
    a.link(False)
    a.wait('LINK DOWN')
    b.wait('LINK DOWN')
    b.attach(True)
    assert witness.ask('timeout', 1, aid, bid, '-', '-') == 'DENY'
    witness.vm.crash()
    b.attach(True)
    assert witness.ask('fenced', 0, aid, bid, '-', '-') == 'DENY'
    time.sleep(10.2)
    # A paused VM can resume. Heartbeat timeout is not a fence.
    a.call('stop')
    a.live()
    b.attach(True)
    a.call('cont')
    a.link(True)
    a.wait('LINK UP', 2)
    b.wait('LINK UP', 2)
    a.link(False)
    a.wait('LINK DOWN', 2)
    b.wait('LINK DOWN', 2)
    if os.environ.get('F2_TOTAL_LOSS') == '1':
        # Leave every guest and service running for the external power cut.
        a.send('unread')
        time.sleep(24)
        raise TimeoutError('missed full lab cut')
    if unread:
        # End C's session while A remains the only active holder. No later
        # authority mutation can race the watchdog's independent record.
        witness.vm.crash()
        persist(d / 'sealed-session.json', witness.state)
        persist(checkpoint, dict(epoch=fence.epoch, decision=fingerprint(witness.state),
                                 boots=sorted(witness.boots), pid=b.p.pid, bid=bid, aid=aid,
                                 primary=a.p.pid, storage=fence.server.pid,
                                 base=base, host=os.getpid()))
        deadline = clock() + 4
        while not (d / 'armed.json').exists():
            if clock() > deadline:
                raise TimeoutError('no external receipt')
            time.sleep(.01)
        for path in witness.images:
            path.rename(path.with_name('lost-authority.raw'))
        a.send('unread')
        # No observer feedback or response is consumed by the controller.
        for _ in range(250):
            a.live()
            time.sleep(.1)
        raise RuntimeError('watchdog did not cut controller power')
    a.send('close')
    before = a.wait('PENDING')
    armed = threading.Event()
    prepared = threading.Event()

    # Only the host observes actual process death. No guest timeout votes.
    def promote():
        fd = os.pidfd_open(a.p.pid)
        try:
            armed.set()
            if not select.select([fd], [], [], 12)[0]:
                raise TimeoutError('no independent exit proof')
            assert a.p.wait(timeout=2) == -9
            fence.prepare(b)
            prepared.set()

        finally:
            os.close(fd)
    with concurrent.futures.ThreadPoolExecutor(1) as pool:
        promotion = pool.submit(promote)
        assert armed.wait(2)
        start = clock()
        a.p.kill()
        assert prepared.wait(12)
        # Fault injector has no role in choosing the replacement or repairing it.
        pinned = witness.state[-1]
        assert witness.ask('activate', 2, bid, 'B', pinned, '-') == 'DENY'
        assert witness.ask('activate', 2, bid, 'B', stale, stale) == 'DENY'
        assert witness.ask('repair', 2, bid, 'B', stale, '-') == 'DENY'
        promotion.result(timeout=3)
        assert fence.owner is None and fence.server is None
        persist(checkpoint, dict(epoch=fence.epoch, decision=fingerprint(witness.state),
                                 boots=sorted(witness.boots), pid=b.p.pid, bid=bid, aid=aid,
                                 before=before, base=base, start=start, host=os.getpid()))
        witness.vm.crash()
        # Detach both the primary witness disk and one data replica. Neither
        # detached file may be consulted during recovery.
        witness.images[0].rename(d / 'detached-authority.raw')
        disks[1].rename(other / 'detached.raw')
        print('Killing controller at prepared handoff. Standby PID', b.p.pid)
        os.kill(os.getpid(), signal.SIGKILL)


def recover_unread(saved, b):
    # Original A and its storage server must still be alive. A timeout or
    # a missing pid is not evidence that the old writer was fenced.
    a = VM.adopt(saved['primary'], saved['aid'], 'A')
    storage = saved['storage']
    assert os.path.samefile('/proc/%d/exe' % storage, shutil.which('qemu-storage-daemon'))
    fence.server = Adopted(storage)
    fence.owner = a
    b.attach(True)
    a.crash()
    assert a.p.poll() == -signal.SIGKILL
    fence.retire()
    compare(disks)
    assert not any(os.path.lexists(p) for p in witness.images)
    record = json.loads((d / 'watchdog.json').read_text())
    witness.rebuild_pair(record, fence.epoch, a.boot)
    assert witness.ask('activate', fence.epoch, a.boot, 'A', record[-1], record[-1]) == 'DENY'
    # Retain the last owner for the fenced transition. No replay of the order.
    fence.owner = a
    b.attach()
    return witness.state[-1]


def restore():
    saved = json.loads(checkpoint.read_text())
    assert saved['host'] != os.getpid()
    bid, aid = saved['bid'], saved['aid']
    expected_children = {saved['pid']}
    if unread:
        assert fingerprint(saved) == os.environ['CHECKPOINT_PIN']
        expected_children.update([saved['primary'], saved['storage']])
    children = set(map(int, Path('/proc/thread-self/children').read_text().split()))
    assert children == expected_children
    b = VM.adopt(saved['pid'], bid)
    base = saved['base']
    fence.epoch = saved['epoch']
    witness.boots = set(saved['boots'])
    witness.expected = saved['decision']
    if unread:
        start = clock()
        pinned = recover_unread(saved, b)
    else:
        start = saved['start']
        witness.start()
        pinned = witness.state[-1]
        fence.grant(b)
        assert disk_hash(other / 'detached.raw') == pinned
    assert b.wait('BASE') == base
    recovered = b.wait('RECOVERED')
    # The test oracle is compared only after B has recovered independently.
    if unread:
        hits = [line.split()[1:] for line in (d / 'A.txt').read_text().splitlines()
                if line.startswith('UNREAD ')]
        assert hits == [recovered] and len(recovered) == 1
    else:
        assert recovered == saved['before']
    before = recovered
    print('recovery seconds', round(clock() - start, 2), flush=True)
    c = VM(1, 'Areturn')
    c.boot = c.wait('BOOT')[1]
    assert c.boot not in (aid, bid) and c.boot not in witness.boots
    c.wait('LINK UP')
    b.wait('LINK UP', 3)
    # Power loss after activation cannot make the same authorization reusable.
    witness.vm.crash()
    witness.images[1].rename(other / 'detached-authority.raw')
    c.attach(True)
    assert witness.ask('activate', 2, bid, 'B', pinned, pinned) == 'DENY'
    b.send('check')
    assert b.wait('AFTER') == before + base
    b.send('stop')
    b.wait('CLEAN')
    b.quit()
    c.attach()
    assert c.wait('BASE') == base and c.wait('RECOVERED') == before
    c.send('stop')
    c.wait('CLEAN')
    c.quit()
    fence.retire()
    compare(disks)
    assert len(witness.boots) == 4 and witness.state[:4] == [3, 'active', 'A', c.boot]
    print('PASS host controller restart, authority loss, replica recovery and return')


try:
    if recovering:
        restore()
    else:
        interrupt()
except BaseException:
    for vm in hosts:
        print(vm.label, vm.log.read_text(errors='replace')[-1200:] if vm.label == 'A' else vm.log.read_text(errors='replace')[-160:])
    raise
finally:
    for vm in hosts:
        if vm.p.poll() is None:
            vm.crash()
    if fence.server and fence.server.poll() is None:
        fence.server.terminate()
        fence.server.wait(timeout=8)
