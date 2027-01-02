"""No engine, signer, witness or network in this guest."""
import os
import time
from pathlib import Path
from evidence import ledger, proof

if not __debug__ or os.getpid() != 1 or os.getuid() != 1000 or not os.path.ismount('/tmp'):
    raise RuntimeError('offline guest only')
assert not any(Path('/' + s).exists() for s in ('primary', 'rollback', 'supervisor', 'custody.test', 'authority.py'))
assert sorted(os.listdir('/sys/class/net')) == ['lo']
folder = Path('/tmp/core/.paper-drill-1')
assert (folder / 'pending').is_dir() and not (folder / 'reconciled').exists()
print('HELD', Path('/proc/sys/kernel/random/boot_id').read_text().strip(), ledger(), proof(folder, 1), flush=True)
time.sleep(30)
