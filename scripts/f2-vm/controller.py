import socket, os, json, time, subprocess as sp, threading, tempfile
import concurrent.futures, select
import hashlib, shutil, stat
from pathlib import Path
from authority import EMPTY
if not __debug__ or os.getuid() == 0:
    raise RuntimeError('requires assertions and an unprivileged host user')
os.umask(0o077)
d = Path(tempfile.mkdtemp(dir=os.getcwd(), prefix='test-'))
other = Path(tempfile.mkdtemp(dir=os.environ['REPLICA_DIR'], prefix='replica-'))
disks = [d / 'A.raw', other / 'B.raw']
sp.run(['truncate', '-s', '256M', disks[0]], check=True)
sp.run(['mkfs.ext4', '-q', '-E', 'root_owner=1000:1000', '-F', disks[0]], check=True)
shutil.copyfile(*disks)
assert disks[0].stat().st_dev != disks[1].stat().st_dev
print('separate filesystems', [p.stat().st_dev for p in disks])

class Witness:
    """Point-to-point virtual serial channel. No network or Paper volume."""

    def __init__(self):
        self.disk = d / 'authority.raw'
        seed = d / 'seed'
        seed.mkdir()
        (seed / 'authority.json').write_text(json.dumps(EMPTY))
        sp.run(['truncate', '-s', '32M', self.disk], check=True)
        sp.run(['mkfs.ext4', '-q', '-F', '-d', seed, '-E',
                'root_owner=1000:1000', self.disk], check=True)
        self.boots = set()
        self.state = EMPTY
        self.vm = None

    def start(self):
        assert self.vm is None or self.vm.p.poll() is not None
        self.vm = VM(3, 'C%d' % len(self.boots), self.disk)
        boot, *record = self.vm.wait('WITNESS')
        assert boot not in self.boots and record == list(map(str, self.state))
        self.boots.add(boot)
        self.seq = 0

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
failure_controls()
fence = Fence(disks)
hosts = []
clock = time.monotonic

class VM:

    def __init__(self, n, label, witness_disk=None):
        self.slot = label[0]
        self.label = label
        q = str(d / (label + '.qmp'))
        self.log = d / (label + '.txt')
        net = 'stream,id=nic,addr.type=unix,addr.path=' + str(d / 'lan') + ',server=' + ('on' if n == 2 else 'off')
        args = ['qemu-system-x86_64', '-nodefaults', '-display', 'none', '-no-reboot', '-machine', 'pc,accel=kvm', '-cpu', 'host', '-smp', '2', '-m', '1152', '-kernel', os.environ['GUEST_KERNEL'], '-initrd', 'initrd', '-append', 'console=ttyS0 quiet panic=1 node=' + str(n) + ' net.ifnames=0', '-qmp', 'unix:' + q + ',server=on,wait=off', '-serial', 'stdio', '-netdev', net, '-device', 'virtio-net-pci,netdev=nic,id=lan,mac=52:54:00:12:23:0' + str(n)]
        if witness_disk is not None:
            args = args[:args.index('-netdev')] + ['-nic', 'none', '-drive',
                'file=%s,if=virtio,format=raw,cache=writethrough' % witness_disk]
            args[args.index('initrd')] = 'witness-initrd'
        self.p = sp.Popen(args, stdin=sp.PIPE, stdout=self.log.open('wb'), stderr=sp.STDOUT)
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
try:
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
    a.send('close')
    before = a.wait('PENDING')
    armed = threading.Event()
    prepared = threading.Event()
    resume = threading.Event()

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
            if not resume.wait(12):
                raise TimeoutError('test barrier')
            fence.grant(b)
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
        witness.vm.crash()
        failed = other / 'detached.raw'
        disks[1].rename(failed)
        assert fence.owner is None and fence.server is None
        resume.set()
        promotion.result(timeout=45)
        assert disk_hash(failed) == pinned
    assert b.wait('BASE') == base and b.wait('RECOVERED') == before
    print('automatic VM handoff seconds', round(clock() - start, 2), flush=True)
    c = VM(1, 'Areturn')
    c.boot = c.wait('BOOT')[1]
    assert c.boot not in (aid, bid) and c.boot not in witness.boots
    c.wait('LINK UP')
    b.wait('LINK UP', 3)
    # Power loss after activation cannot make the same authorization reusable.
    witness.vm.crash()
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
    print('PASS three-VM authority, controller losses, replica recovery and return')
except BaseException:
    for vm in hosts:
        print(vm.label, vm.log.read_text(errors='replace')[:840])
    raise
finally:
    for vm in hosts:
        if vm.p.poll() is None:
            vm.crash()
    if fence.server and fence.server.poll() is None:
        fence.server.terminate()
        fence.server.wait(timeout=8)
