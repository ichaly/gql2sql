"""Run upstream Go assertions independently against a freshly seeded candidate."""

import concurrent.futures
import csv
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import uuid
from contextlib import contextmanager, nullcontext
from pathlib import Path

from suite import FILES, NO_OUTPUT


def sql(container, arg, data):
    return subprocess.run(
        ["docker", "exec", "-i", container, *arg],
        input=data,
        text=True,
        check=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.PIPE,
        timeout=45,
    )


@contextmanager
def fresh_db(dialect, work, upstream, directory):
    name = "gj_" + uuid.uuid4().hex[:18]
    if dialect == "sqlite":
        db = Path(directory) / "case.sqlite"
        shutil.copyfile(work / "seed.sqlite", db)
        yield str(db)
        return
    if dialect == "postgres":
        container = (work / "pg.id").read_text().strip()
        admin = [
            "psql",
            "-X",
            "-q",
            "-v",
            "ON_ERROR_STOP=1",
            "-U",
            "postgres",
            "-d",
            "postgres",
        ]
        sql(container, admin, "CREATE DATABASE " + name + " TEMPLATE graphjin_seed;")
        try:
            port = subprocess.check_output(
                ["docker", "port", container, "5432/tcp"], text=True
            ).strip()
            yield "postgres://postgres@" + port + "/" + name + "?sslmode=disable"
        finally:
            sql(container, admin, "DROP DATABASE " + name + ";")
        return
    container = (work / "mysql.id").read_text().strip()
    admin = ["mysql", "-uroot"]
    sql(container, admin, "CREATE DATABASE " + name + ";")
    try:
        fixture = (upstream / "tests/mysql.sql").read_text()
        assert fixture.startswith("USE db;")
        sql(container, admin, "USE " + name + ";" + fixture[len("USE db;") :])
        port = subprocess.check_output(
            ["docker", "port", container, "3306/tcp"], text=True
        ).strip()
        yield "root@tcp(" + port + ")/" + name + "?parseTime=true"
    finally:
        sql(container, admin, "DROP DATABASE " + name + ";")


OUTSIDE = re.compile(
    r"remote|openapi|mongo|bigquery|snowflake|cassandra|redshift|clickhouse|workflow|mcp",
    re.I,
)
REVIEW = re.compile(r"exploit|inject|adversarial|malicious|fuzz|systemroot", re.I)
PG_ONLY = {
    "tests/query_pg_test.go",
    "tests/intro_test.go",
    "tests/adventureworks_test.go",
}


def execute(case, read_dsn=None):
    dialect, lane, function, upstream, work, binary = case
    test_name = "TestObserved" + function if function in NO_OUTPUT else function
    with tempfile.TemporaryDirectory(dir=work) as folder:
        audit = Path(folder) / "audit"
        documents = Path(folder) / "documents"
        connection = (
            nullcontext(read_dsn)
            if read_dsn
            else fresh_db(dialect, work, upstream, folder)
        )
        with connection as dsn:
            env = dict(
                os.environ,
                GRAPHJIN_CASE_AUDIT=str(audit),
                GRAPHJIN_CASE_DSN=dsn,
                GRAPHJIN_CASE_ADVENTUREWORKS="1" if read_dsn else "0",
                GRAPHJIN_CASE_DIALECT=dialect,
                GRAPHJIN_CASE_LANE=lane,
                GRAPHJIN_CASE_DOCUMENTS=str(documents),
            )
            # Cursor subscriptions insert 14 messages three seconds apart.
            deadline = 65 if function.startswith("Example_subscription") else 15
            try:
                r = subprocess.run(
                    [
                        binary,
                        "-test.v",
                        f"-test.timeout={deadline}s",
                        "-test.run=^" + test_name + "$",
                    ],
                    cwd=folder,
                    env=env,
                    text=True,
                    capture_output=True,
                    timeout=deadline + 5,
                )
                log = r.stdout + r.stderr
            except subprocess.TimeoutExpired:
                return [dialect, lane, function, "timeout", "test deadline expired"]
            events = audit.read_text().splitlines() if audit.exists() else []
            unsupported = next((e for e in events if e.startswith("unmapped")), None)
            if unsupported:
                return [dialect, lane, function, "setup-gap", unsupported]
            if r.returncode == 0:
                if function in NO_OUTPUT:
                    status = "no-oracle" if "result" in events else "rejected"
                    return [
                        dialect,
                        lane,
                        function,
                        status,
                        "original example invoked; upstream has no Output assertion",
                    ]
                if (
                    re.search(r"^--- SKIP: " + re.escape(function) + r" ", log, re.M)
                    or "operation" not in events
                ):
                    return [
                        dialect,
                        lane,
                        function,
                        "skipped",
                        "upstream skipped or did not call the candidate",
                    ]
                if re.search(r"--- SKIP: " + re.escape(function) + r"/", log):
                    return [
                        dialect,
                        lane,
                        function,
                        "partial",
                        "upstream skipped some subtests",
                    ]
                if "result" not in events:
                    return [
                        dialect,
                        lane,
                        function,
                        "negative-only",
                        "no successful candidate response; inspect expected error",
                    ]
                if not any(e.startswith("subscription error") for e in events):
                    if documents.exists() and lane == "explicit":
                        records = [
                            json.loads(line)
                            for line in documents.read_text().splitlines()
                        ]
                        return [
                            dialect,
                            lane,
                            function,
                            "passed",
                            "upstream assertion passed",
                            records,
                        ]
                    return [
                        dialect,
                        lane,
                        function,
                        "passed",
                        "upstream assertion passed",
                    ]
            flat = log.splitlines()
            for marker in [
                "panic: test timed out",
                "got:",
                "Error:",
                "panic:",
                "Error Trace:",
            ]:
                match = next((i for i, line in enumerate(flat) if marker in line), None)
                if match is not None:
                    details = " ".join(flat[match : match + 2]).strip()
                    if marker == "panic: test timed out":
                        return [dialect, lane, function, "timeout", details[:250]]
                    break
            else:
                details = next((x for x in flat if "FAIL" in x), "failed")
            return [dialect, lane, function, "failed", details[:250]]


def run(upstream, work, report, dialects, lanes):
    binary = str(work / "original/suite")
    known = subprocess.check_output(
        [binary, "-test.list", "^(Example|Test)"], text=True
    ).splitlines()
    src = {}
    for item in (report / "upstream-tests.txt").read_text().splitlines():
        path, func = item.split("#")
        src[func] = path
    # The binary also links local project tests. Fail before running a local
    # check as an upstream assertion merely because their names coincide.
    sources = {f"tests/{name}_test.go" for name in [*FILES, "core", "adventureworks"]}
    for name in known:
        func = name.removeprefix("TestObserved")
        if func in src and src[func] not in sources:
            raise ValueError(f"local test shadows upstream {src[func]}#{func}")
    # Every omitted upstream function remains visible in the inventory.
    tasks = []
    for dialect in dialects:
        for lane in lanes:
            for test_name in known:
                func = test_name.removeprefix("TestObserved")
                if func not in src or OUTSIDE.search(func) or REVIEW.search(func):
                    continue
                if src[func] == "tests/adventureworks_test.go":
                    continue
                if dialect != "postgres" and src[func] in PG_ONLY:
                    continue
                tasks.append((dialect, lane, func, upstream, work, binary))

    def guarded(task):
        try:
            return execute(task)
        except (OSError, subprocess.SubprocessError) as err:
            return [*task[:3], "fixture-error", str(err)[:250]]

    file = report / ("assertions-" + "-".join(dialects) + ".tsv")
    evidence = report / ("equivalents-" + "-".join(dialects) + ".jsonl")
    with evidence.open("w") as eq, file.open(
        "w"
    ) as f, concurrent.futures.ThreadPoolExecutor(
        max_workers=int(os.environ.get("GRAPHJIN_WORKERS", "4"))
    ) as executor:
        w = csv.writer(f, delimiter="\t")
        w.writerow(["db", "lane", "function", "status", "detail"])
        for row in executor.map(guarded, tasks):
            w.writerow(row[:5])
            if len(row) == 6:
                for document in row[5]:
                    eq.write(
                        json.dumps(
                            dict(db=row[0], function=row[2], **document),
                            ensure_ascii=False,
                        )
                        + "\n"
                    )
            f.flush()


if __name__ == "__main__":
    run(
        Path(sys.argv[1]),
        Path(sys.argv[2]),
        Path(sys.argv[3]),
        sys.argv[4].split(","),
        ["original", "explicit"],
    )
