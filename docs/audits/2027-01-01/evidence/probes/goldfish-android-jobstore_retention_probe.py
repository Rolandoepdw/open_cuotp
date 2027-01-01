import sqlite3
db = sqlite3.connect(":memory:")
db.execute("""CREATE TABLE jobs (attempt_id TEXT PRIMARY KEY, job_id TEXT NOT NULL, phone TEXT NOT NULL, body TEXT NOT NULL, slot INTEGER NOT NULL, expires_at INTEGER NOT NULL, state TEXT NOT NULL, sent_code INTEGER, delivery_code INTEGER, error TEXT, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)""")
now = 10_000_000_000
rows = [
 ("acc","j","+5355550101","code1234","accepted", now-4_000_000),
 ("comm","j","+5355550101","code1234","committed", now-8*86400_000),
 ("send","j","+5355550101","code1234","sending", now-8*86400_000),
 ("sent_old","j","+5355550101","code1234","sent", now-8*86400_000),
 ("sent_new","j","+5355550101","code1234","sent", now-1000),
]
for a,_,p,b,st,u in rows:
    db.execute("INSERT INTO jobs VALUES (?,?,?,?,?,?,?,?,?,?,?,?)",(a,"j",p,b,0,0,st,None,None,None,now,u))
db.execute("DELETE FROM jobs WHERE state = 'accepted' AND updated_at < ?", (str(now-3_600_000),))
db.execute("DELETE FROM jobs WHERE state IN ('sent','delivered','failed') AND updated_at < ?", (str(now-7*24*3_600_000),))
print("remaining after prune(now):", [r[0] for r in db.execute("SELECT attempt_id FROM jobs ORDER BY attempt_id")])
print("replay query now:", [r[0] for r in db.execute("SELECT attempt_id FROM jobs WHERE state IN ('sent','delivered','failed') AND updated_at >= ? ORDER BY updated_at DESC LIMIT 500", (str(now-24*3_600_000),))])
