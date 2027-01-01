"""Read-only ledger assertions shared by execution and offline salvage."""
import hashlib
import os
import sqlite3


def counts():
    return [sqlite3.connect('file:/tmp/core/' + d + '/' + d + '.sqlite?mode=ro', uri=True).execute('SELECT count(*) FROM ' + table).fetchone()[0] for d, table in [('tasks', 'task_runs'), ('trade', 'trade_effects'), ('trade', 'paper_fills')]]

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
