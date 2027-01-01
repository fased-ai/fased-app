"""Offline, single-use conversion for the December BTC research fixture.

Run in a private staging folder with DuckDB 1.4.3, week/{trades,orderbook,
mark_price}/BTC.parquet renamed by folder, plus Hyperliquid rates.json.
Source: CryptoHFTData https://www.cryptohftdata.com/ (CC BY-NC 4.0)
https://huggingface.co/datasets/cryptohftdata/hyperliquid-perps-top10
revision 7f633ae3359405da4215c6a9099dc8da8671a53b. No data distributed.
"""
import gzip
import hashlib
import json
import os
from pathlib import Path

import duckdb


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def require(condition, what):
    if not condition:
        raise ValueError(what)


os.umask(0o077)
for name, expected in {
    "trades.parquet": "c2f0cdd8f1f1b62b2b6ea671cf6c4565663d99d03475830ca7f87acb40f38b86",
    "orderbook.parquet": "27adcb4bf7f61ef955badd1f3b7516c3b600dc4b47a8e1e1aa80179d1dd58cf7",
    "mark_price.parquet": "7463fbeb1fde550733d25487f4adb9922fab2641fccc761e87f0afd6fc5f9b7a",
    "rates.json": "7fc7654d6d00fd176cb64a7bcb86d9d66d05e65eb41bfca535667e5663c02366",
}.items():
    require(sha(Path(name)) == expected, name)

start = 1796256000
rates = json.loads(Path("rates.json").read_bytes())
require(len(rates) == 168, "hour count")
for hour, rate in enumerate(rates):
    require(rate["time"] // 1000 == start + hour * 3600 and rate["coin"] == "BTC", hour)

out = Path("converted")
out.mkdir()
db = duckdb.connect(config={"threads": 3, "memory_limit": "2GB"})
# Preserve the exchange clock. Round reception up, never make data earlier.
base = "'hyperliquid', symbol, event_time*1000, (received_time+999)//1000"
header = "exchange,symbol,timestamp,local_timestamp,"
book_header = ",".join(f"{s}s[{i}].{k}" for i in range(5)
                       for s in ("ask", "bid") for k in ("price", "amount"))
# File rows are grouped in 40s. Select by sorted price, not position.
book_cols = ",".join(f"max({k}) filter(side='{s}' and level_num={i}) as {s}_{k}_{i}"
                     for i in range(1, 6) for s in ("ask", "bid") for k in ("price", "quantity"))
names = ",".join(f"{s}_{k}_{i}" for i in range(1, 6)
                 for s in ("ask", "bid") for k in ("price", "quantity"))
for index in range(7):
    day = out / f"2026-12-{3+index:02}"
    day.mkdir()
    lo = (start + index * 86400) * 10**9
    bounds = f"received_time >= {lo} and received_time < {lo+86400*10**9}"
    db.execute(f"""create or replace temp table books as
        select seq,min(symbol) symbol,min(event_time) event_time,
        min(received_time) received_time, {book_cols},
        min(event_time)=max(event_time) and min(received_time)=max(received_time)
        and countif(side='ask')=20 and countif(side='bid')=20 as complete_book
        from (select file_row_number//40 seq, symbol,event_time,received_time,
        side,price,quantity,row_number() over(partition by file_row_number//40,side
        order by if(side='bid',-price::double,price::double)) level_num
        from read_parquet('orderbook.parquet',file_row_number=true)
        where {bounds}) group by seq""")
    require(db.execute("select bool_and(complete_book) from books").fetchone()[0], day)
    # A delayed older snapshot must never supersede a newer book.
    valid = """select *,max(event_time) over(order by seq rows between
               unbounded preceding and current row) latest from books"""
    print(day, "regressing books omitted", db.execute(
        f"select count(*) from ({valid}) where event_time<latest").fetchone()[0])
    hashes = []
    for name, columns, query in [
        ("trades", "id,side,price,amount",
         f"""select {base},trade_id,if(is_buyer_maker,'sell','buy'),price,quantity
         from read_parquet('trades.parquet',file_row_number=true)
         where {bounds} order by file_row_number"""),
        ("book_snapshot_5", book_header,
         f"select {base},{names} from ({valid}) where event_time=latest order by seq"),
        ("derivative_ticker",
         "funding_timestamp,funding_rate,predicted_funding_rate,open_interest,last_price,index_price,mark_price",
         f"""select {base},null,null,funding_rate,null,null,index_price,mark_price
         from 'mark_price.parquet' where {bounds} order by received_time"""),
    ]:
        path = day / (name + ".gz")
        db.execute(f"copy ({query}) to 'converted/rows.csv' (format csv,header false)")
        with open("converted/rows.csv","rb") as src, gzip.GzipFile(str(path),"xb",compresslevel=3,mtime=0) as dst:
            dst.write((header+columns+"\n").encode())
            count = 0
            while chunk := src.read(1024*1024):
                count += chunk.count(b"\n")
                dst.write(chunk)
        Path("converted/rows.csv").unlink()
        print(name, count, path.stat().st_size)
        require(0 < path.stat().st_size <= 64*1024**2, name)
        hashes.append(sha(path))
    funding = day / "funding.json"
    funding.write_text(json.dumps(rates[index*24:(index+1)*24]))
    (day / "sha256.json").write_text(json.dumps(hashes + [sha(funding)]))
