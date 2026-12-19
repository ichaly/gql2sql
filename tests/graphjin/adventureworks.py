"""Run the 22 original cross-schema assertions on upstream DDL and public sample data."""

import argparse
import csv
import hashlib
import json
import re
import subprocess
import tempfile
from collections import defaultdict
from pathlib import Path
from urllib.parse import urlencode

from assertions import execute

ARCHIVE = "https://raw.githubusercontent.com/timchapman/postgresql-adventureworks/c7569d92771d1f33c764938f50207bb14e3c30ed/AdventureWorksPG.gz"
DIGEST = "d1c7f7d761daf2dece57e099f37363fe316864fbc4c5f0ea3c6ca1c702217fe5"
COLUMNS = """SELECT c.table_schema, c.table_name, c.column_name
FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema,table_name)
WHERE t.table_type='BASE TABLE' AND c.is_generated='NEVER'
AND c.table_schema IN ('production','sales','person','humanresources','purchasing')
ORDER BY 1,2,c.ordinal_position"""


def psql(name):
    return ["psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", name]


def columns(docker, name):
    result = subprocess.check_output([*docker, *psql(name), "-c", COLUMNS], text=True)
    tables = defaultdict(list)
    for row in result.splitlines():
        schema, table, col = row.split("|")
        tables[schema, table].append(col)
    return tables


def pipe(docker, source, target):
    with subprocess.Popen(docker + source, stdout=subprocess.PIPE) as read:
        subprocess.run(
            docker + target, stdin=read.stdout, check=True, stdout=subprocess.DEVNULL
        )
        read.stdout.close()
        if read.wait():
            raise RuntimeError("could not export the upstream schema or sample rows")


def sample_archive(directory):
    def verified(path):
        digest = hashlib.sha256()
        with path.open("rb") as src:
            while chunk := src.read(256 * 1024):
                digest.update(chunk)
        return digest.hexdigest() == DIGEST

    # Never publish partial downloads, even when several suites start together.
    archive = directory / f"adventureworks-{DIGEST}.gz"
    if archive.is_file() and verified(archive):
        return archive
    directory.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=directory) as tmp:
        data = Path(tmp) / archive.name
        subprocess.run(
            ["curl", "-fsSL", "--retry", "2", "--max-time", "600", "-o", str(data), ARCHIVE],
            check=True,
        )
        if not verified(data):
            raise ValueError("unexpected AdventureWorks archive digest")
        data.replace(archive)
    return archive


def prepare(docker, upstream):
    archive = sample_archive(Path(__file__).resolve().parents[1] / ".cache" / "fixtures")
    for name in ("aw", "aw_source", "aw_rebuilt"):
        subprocess.run(docker + ["createdb", "-U", "postgres", name], check=True)
    with archive.open("rb") as data:
        subprocess.run(
            docker
            + [
                "pg_restore",
                "--no-owner",
                "--no-acl",
                "--exit-on-error",
                "-U",
                "postgres",
                "-d",
                "aw_source",
            ],
            stdin=data,
            check=True,
        )
    with (upstream / "tests-large/01_adventureworks_schema.sql").open("rb") as ddl:
        subprocess.run(
            docker + psql("aw"), stdin=ddl, check=True, stdout=subprocess.DEVNULL
        )

    def schema(section):
        pipe(
            docker,
            [
                "pg_dump",
                "--schema-only",
                "--section=" + section,
                "--no-owner",
                "--no-acl",
                "-U",
                "postgres",
                "aw",
            ],
            psql("aw_rebuilt"),
        )

    schema("pre-data")
    source = columns(docker, "aw_source")
    for (ns, table), cols in columns(docker, "aw_rebuilt").items():
        names = ",".join('"' + col + '"' for col in cols if col in source[ns, table])
        copy = f'COPY "{ns}"."{table}"({names})'
        pipe(
            docker,
            psql("aw_source") + ["-c", copy + " TO STDOUT"],
            psql("aw_rebuilt") + ["-c", copy + " FROM STDIN"],
        )
    schema("post-data")


def export_documents(report):
    operations = []
    variables = {}
    with (report / "equivalents-adventureworks.jsonl").open() as evidence:
        for line in evidence:
            doc = json.loads(line)
            name = doc["function"].removeprefix("TestAdventureWorks")
            body = re.sub(r"^query\s*", "", doc["query"]).lstrip()
            if not body.startswith(("{", "(")):
                raise ValueError(f"{name}: unexpected operation header")
            operations.append(f"query {name} {body}")
            if doc["variables"]:
                variables[name] = doc["variables"]
    header = ("# GraphJin v3.28.38 AdventureWorks queries, adapted for gql2sql introspection.\n"
              "# Copyright 2022 Vikram Rangnekar. Apache-2.0. See the accompanying LICENSE and NOTICE.\n")
    (report / "adventureworks.graphql").write_text(header + "\n" + "\n\n".join(operations) + "\n")
    (report / "adventureworks-variables.json").write_text(json.dumps(variables, indent=2) + "\n")


def observe(container, upstream, work, report, binary, case=None):
    docker = ["docker", "exec", "-i", container]
    sales = subprocess.check_output(
        docker
        + psql("aw_rebuilt")
        + ["-c", "SELECT count(*) FROM sales.salesorderdetail"],
        text=True,
    ).strip()
    if sales != "121317":
        raise ValueError("incomplete AdventureWorks fixture")
    schemas = {table: ns for ns, table in columns(docker, "aw_rebuilt")}
    port = subprocess.check_output(
        ["docker", "port", container, "5432/tcp"], text=True
    ).strip()
    code = (upstream / "tests/adventureworks_test.go").read_text()
    bodies = re.findall(
        r"^func (TestAdventureWorks\w+)\(.*?\n(.*?)^}", code, re.M | re.S
    )
    cases = [(name, body) for name, body in bodies if name not in ("TestAdventureWorksDiscovery", "TestAdventureWorksSetup")]
    if len(cases) != 22 or len(dict(cases)) != 22:
        raise ValueError("expected exactly 22 distinct upstream AdventureWorks queries")
    if case:
        cases = [(name, body) for name, body in cases if name == "TestAdventureWorks" + case]
        if not cases:
            raise ValueError(f"unknown AdventureWorks query: {case}")
        report = report / "cases" / case
    report.mkdir(parents=True, exist_ok=True)
    counts = {"original": 0, "explicit": 0}
    with (report / "adventureworks.tsv").open("w") as file, (
        report / "equivalents-adventureworks.jsonl"
    ).open("w") as evidence:
        writer = csv.writer(file, delimiter="\t", lineterminator="\n")
        writer.writerow(["db", "lane", "function", "status", "detail", "search_path"])
        for name, body in cases:
            root = re.search(
                r"\bquery\s*(?:\w+\s*)?(?:\([^)]*\)\s*)?\{\s*(?:\w+\s*:\s*)?(\w+)", body
            ).group(1)
            ns = schemas[root]
            options = urlencode(
                dict(
                    sslmode="disable",
                    search_path=ns + ",public",
                    default_transaction_read_only="on",
                )
            )
            dsn = "postgres://postgres@" + port + "/aw_rebuilt?" + options
            for lane in ("original", "explicit"):
                row = execute(
                    ("postgres", lane, name, upstream, work, str(binary)), read_dsn=dsn
                )
                writer.writerow([*row[:5], ns])
                counts[lane] += row[3] == "passed"
                if len(row) == 6:
                    if len(row[5]) != 1:
                        raise ValueError(f"{name}: expected one GraphQL operation")
                    record = dict(db="postgres", function=name, search_path=ns, **row[5][0])
                    evidence.write(json.dumps(record) + "\n")
                file.flush()

    export_documents(report)
    for lane, passed in counts.items():
        print(f"AdventureWorks {lane}: {passed}/{len(cases)}")
    passed = counts["explicit"] == len(cases)
    if passed and not case:
        sample = Path(__file__).parent / "testdata/adventureworks/queries.graphql"
        if sample.read_bytes() != (report / "adventureworks.graphql").read_bytes():
            raise ValueError(f"refresh {sample} from {report / 'adventureworks.graphql'}")
    return passed


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    for name in ("upstream", "work", "report"):
        parser.add_argument(name, type=Path)
    parser.add_argument("container")
    parser.add_argument("--case", help="TestAdventureWorks 后的用例名，例如 CompositeFKJoin")
    parser.add_argument("--require-all", action="store_true")
    args = parser.parse_args()
    prepare(["docker", "exec", "-i", args.container], args.upstream)
    passed = observe(args.container, args.upstream, args.work, args.report, args.work / "original/suite", args.case)
    if args.require_all and not passed:
        raise SystemExit(1)
