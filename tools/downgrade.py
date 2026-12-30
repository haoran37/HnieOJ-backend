"""Offline HnieOJ schema downgrade. Run from a trusted checkout after shutdown."""
import argparse
import hashlib
import os
import sqlite3
import tempfile
from contextlib import closing
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def catalog(db):
    return {(kind, name): (table, sql) for kind, name, table, sql in db.execute(
        "SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE sql IS NOT NULL")}


def expected():
    with closing(sqlite3.connect(":memory:")) as model:
        model.executescript((ROOT / "schema.sql").read_text(encoding="utf8"))
        result = {25: catalog(model)}
        for version, migration in [(26, "026_phase1b_perf.sql"), (27, "027_phase1b1_perf.sql")]:
            model.executescript((ROOT / "migrations" / migration).read_text(encoding="utf8"))
            result[version] = catalog(model)
        return result


def check(db, version, models):
    if db.execute("PRAGMA user_version").fetchone() != (version,):
        raise ValueError("unexpected schema version")
    actual = catalog(db)
    for name in ("users", "submissions", "problems", "score_job", "contribution_event"):
        if ("table", name) not in actual:
            raise ValueError("missing application table: " + name)
    # Older upgrades may have different base DDL. Pin every incremental
    # definition, including triggers, and reject extra dependents.
    additions = models[27].keys() - models[25].keys()
    tables = {name for kind, name in additions if kind == "table"}
    for key in additions:
        if actual.get(key) != models[version].get(key):
            raise ValueError("unexpected object: " + key[1])
    for key, (table, sql) in actual.items():
        if key not in additions and (table in tables or any(
                name in sql.lower() for name in tables)):
            raise ValueError("unexpected dependency: " + key[1])


def integrity(db):
    if db.execute("PRAGMA integrity_check").fetchone() != ("ok",):
        raise ValueError("integrity check failed")
    if db.execute("PRAGMA foreign_key_check").fetchone():
        raise ValueError("foreign key violation")


def backup(db, folder, models):
    with tempfile.NamedTemporaryFile(dir=folder, prefix="pre-v27-", suffix=".partial",
                                     delete=False) as tmp:
        path = Path(tmp.name)
    with closing(sqlite3.connect(path)) as copy:
        db.backup(copy)
        check(copy, 27, models)
        integrity(copy)
    with path.open("r+b") as stream:
        os.fsync(stream.fileno())
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
    ready = path.with_suffix(".sqlite")
    if ready.exists():
        raise FileExistsError(ready)
    path.rename(ready)
    print("backup", ready.name, digest, flush=True)


def downgrade(path, target):
    if (target not in (25, 26) or not path.is_absolute() or path.name != "oj.db"
            or path.resolve(strict=True) != path or not path.is_file()
            or path.stat().st_nlink != 1 or path.stat().st_size < 512):
        raise ValueError("expected an existing absolute physical path to oj.db")
    models = expected()
    with closing(sqlite3.connect(path.as_uri() + "?mode=rw", uri=True,
                                 timeout=0, isolation_level=None)) as db:
        db.execute("PRAGMA foreign_keys=ON")
        db.execute("PRAGMA synchronous=FULL")
        # Retain SQLite's exclusive file lock across the backup and DDL.
        if db.execute("PRAGMA locking_mode=EXCLUSIVE").fetchone() != ("exclusive",):
            raise RuntimeError("exclusive locking unavailable")
        db.execute("BEGIN EXCLUSIVE")
        check(db, 27, models)
        db.commit()
        backup(db, path.parent, models)
        db.execute("BEGIN EXCLUSIVE")
        try:
            check(db, 27, models)
            drop = models[27].keys() - models[target].keys()
            for kind in ("trigger", "index", "table"):
                for obj, name in sorted(drop):
                    if obj == kind:
                        db.execute(f'DROP {kind} "{name}"')
            db.execute(f"PRAGMA user_version={target}")
            check(db, target, models)
            if db.execute("PRAGMA foreign_key_check").fetchone():
                raise ValueError("foreign key violation")
            db.commit()
        except BaseException:
            db.rollback()
            raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path)
    parser.add_argument("target", type=int, choices=(25, 26))
    args = parser.parse_args()
    downgrade(args.database, args.target)
