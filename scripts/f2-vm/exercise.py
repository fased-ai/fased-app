import socket, http.client

def private():
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(2)
    s.connect('/tmp/core/core.sock')
    with s:
        s.sendall(b'GET /api/v1/health?restart=check HTTP/1.1\r\nHost: 127.0.0.1:17255\r\nConnection: close\r\n\r\n')
        r = http.client.HTTPResponse(s)
        r.begin()
        assert r.status == 200, r.status
        return json.loads(r.read())
import subprocess as sp, os, time, json, sqlite3
if not __debug__ or os.getpid() != 1 or os.getuid() != 1000 or not os.path.ismount('/tmp'):
    raise RuntimeError('guest init only')
os.umask(0o077)
runner = ['/custody.test', '-test.run=^TestDisposablePairSigner$']
assert os.getuid() == 1000
first = not os.path.exists('/tmp/instance')
if first:
    sp.run(runner, env=dict(os.environ, SEED='1'), check=True)
if first:
    sp.run(['/core.test', '-test.run=^TestSeedPairQA$'], check=True)
for lock in ('/tmp/core/instance.lock', '/tmp/signer/signer-vault/signer.lock'):
    try:
        os.close(os.open(lock, os.O_RDWR | os.O_CREAT, 384))
        raise AssertionError('legacy open succeeded')
    except IsADirectoryError:
        pass

def gen():
    return int(open('/tmp/authority/file').read().splitlines()[-1])
old = gen()
print('MOUNTED', old, os.stat('/tmp').st_dev)
assert old == 0 and first or (old in [1, 2] and (not first))
for path in ['/tmp/app', '/tmp/owner', '/tmp/stop', '/tmp/core/core.sock']:
    if os.path.exists(path):
        os.unlink(path)
signer = sp.Popen(runner)
for i in range(150):
    if os.path.exists('/tmp/owner'):
        break
    assert signer.poll() == None
    time.sleep(0.04)
port = '127.0.0.1:17255'

def counts():
    return [sqlite3.connect('file:/tmp/core/' + d + '/' + d + '.sqlite?mode=ro', uri=True).execute('SELECT count(*) FROM ' + table).fetchone()[0] for d, table in [('tasks', 'task_runs'), ('trade', 'trade_effects'), ('trade', 'paper_fills')]]
import hashlib
iid = open('/tmp/instance', 'rb').read()
assert iid
if first:
    with open('/tmp/instance', 'rb') as identity:
        os.fsync(identity.fileno())
v = '/tmp/signer/signer-vault'

def rootpin(root, vault, auth):
    h = hashlib.sha256()
    for p in [root, vault, os.path.dirname(auth), auth, root + '/core.sqlite', vault + '/custody.sqlite', root + '/tasks/tasks.sqlite', root + '/trade/trade.sqlite', root + '/automation/automation.sqlite', root + '/agents.sqlite', root + '/predictions/polymarket.sqlite', root + '/paper.authority', vault + '/paper.authority', root + '/.paper-locks/instance.lock', vault + '/.paper-locks/signer.lock']:
        st = os.stat(p, follow_symlinks=False)
        h.update(f'"{p}" {st.st_dev}:{st.st_ino}\n'.encode())
    return h.hexdigest()
a = '/tmp/authority/file'
pin = rootpin('/tmp/core', v, a)
if first:
    with open(a + '.ready', 'x') as f:
        f.write('0 ' + pin + '\n')
        f.flush()
        os.fsync(f.fileno())
assert open(a + '.ready').read() == str(old) + ' ' + pin + '\n'
base = ['/tmp/core', '/tmp/app', '/tmp/owner', port, hashlib.sha256(iid).hexdigest(), v, a, pin]

def run(n):
    return sp.Popen(['/supervisor', '--managed'] + base, stderr=open('/tmp/log', 'wb'))

def ready(p, n, role):
    for i in range(400):
        log = open('/tmp/log').read()
        if p.poll() != None:
            raise Exception(('monitor exit', p.returncode, log[-200:]))
        if 'Paper generation %d ready' % n in log:
            break
        time.sleep(0.075)
    else:
        raise Exception(('monitor not armed', gen(), log[-200:], private()['status']))
    assert open(a + '.ready').read() == str(n) + ' ' + pin + '\n'
    assert private()['instanceId'].encode() == iid and gen() == n
    ids = [int(s) for s in os.listdir('/proc') if s.isdigit() and os.path.realpath('/proc/' + s + '/exe') == '/' + role]
    assert len(ids) == 1, ids
    print('PASS', role, n, flush=True)
    return ids[0]
os.environ['FASED_PAPER_DRILL_GENERATION'] = '1'

def proof(folder, pending):
    d = sqlite3.connect('file:' + str(folder) + '/trade/trade.sqlite?mode=ro', uri=True)
    assert d.execute('pragma quick_check').fetchall() == [('ok',)]
    assert d.execute('select active,resume_pending from trade_kill').fetchall() == [(1, 0)]
    assert d.execute('select quantity,status from paper_positions').fetchall() == [(1.5, 'open')]
    assert d.execute('select side,quantity,task_pending,reduce_only from paper_fills order by side').fetchall() == [('buy', 2, 0, 0), ('sell', 0.5, pending, 1)]
    assert d.execute('select count(*) from trade_reservations').fetchone() == (0,)
    digest = hashlib.sha256()
    for q in ['select id,side,quantity,price,fee_usd from paper_fills order by side', 'select * from paper_account', 'select * from paper_positions', 'select * from trade_plans order by rowid']:
        digest.update(repr(d.execute(q).fetchall()).encode())
    d.close()
    if not pending:
        assert os.path.isdir(str(folder) + '/reconciled')
        j = sqlite3.connect('file:' + str(folder) + '/desk/desk.sqlite?mode=ro', uri=True)
        assert j.execute('select count(*) from desk_journal').fetchone() == (1,)
        j.close()
    else:
        assert not os.path.exists(str(folder) + '/desk')
    return digest.hexdigest()

def ledger():
    assert counts() == [0, 0, 1]
    with sqlite3.connect('file:/tmp/core/trade/trade.sqlite?mode=ro', uri=True) as db:
        assert db.execute('select active,resume_pending from trade_kill').fetchall() == [(1, 0)]
        assert db.execute('select count(*) from trade_reservations').fetchone() == (0,)
        assert db.execute('pragma quick_check').fetchone() == ('ok',)
        return hashlib.sha256(repr([db.execute('select * from ' + t + ' order by rowid').fetchall() for t in ['paper_account', 'trade_plans', 'paper_fills', 'paper_positions']]).encode()).hexdigest()
folder = '/tmp/core/.paper-drill-1'
p = run(old)
child = ready(p, old + 1, 'primary')

def check():
    h = private()['capabilities']
    assert h['restartReady'] and h['workersHealthy'] and h['protectedSigner'] and (not h['financialExecution']) and (not h['walletSigner'])
    return ledger()
print('BASE', check())
if first:
    action = input()
    assert action in ('close', 'unread')
    s = socket.socket(socket.AF_UNIX)
    s.settimeout(8)
    s.connect('/tmp/core/core.sock')
    c = http.client.HTTPConnection(port)
    c.sock = s
    c.request('POST', '/api/v1/health?restart=hold', headers={'X-Fased-Instance': iid.decode(), 'X-Fased-Paper-Drill': 'close-v1'})
    if action == 'unread':
        # Independent observer only. Never read the HTTP response or retry.
        print("Observer waiting",flush=True)
        deadline = time.monotonic() + 12
        while not os.path.isdir(folder + '/pending'):
            if time.monotonic() > deadline:
                raise TimeoutError('no committed close')
            time.sleep(.005)
        print('UNREAD', proof(folder, 1), flush=True)
        time.sleep(15)
        raise RuntimeError('missed unacknowledged execution boundary')
    r = c.getresponse()
    assert r.status == 200 and r.getheader('X-Fased-Paper-Drill') == 'pending-close', (r.status, r.readline()[:128])
    assert r.getheader('X-Fased-Drain') == 'held'
    before = proof(folder, 1)
    print('PENDING', before)
    time.sleep(10)
    raise Exception('missed crash boundary')
else:
    print('RECOVERED', proof(folder, 0))
    while True:
        action = input()
        if action == 'stop':
            break
        assert action == 'check'
        print('AFTER', proof(folder, 0), check())
    p.terminate()
    assert p.wait(timeout=14) == 0
    open('/tmp/stop', 'w').close()
    assert signer.wait(timeout=8) == 0
    os.sync()
    print('CLEAN', old + 1)
    time.sleep(60)
