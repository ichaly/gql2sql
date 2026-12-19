"""Join every named upstream integration function with the two execution lanes."""

import argparse
import csv
import hashlib
import json
import re
from collections import Counter
from pathlib import Path

from assertions import PG_ONLY

DATABASES = ("postgres", "mysql", "sqlite")
LANES = ("original", "explicit")

POSTGRES_NOTES = {
    "tests/adventureworks_test.go": "上游 AdventureWorks DDL 与数据仅在 PostgreSQL 装载，见 adventureworks.tsv",
    "tests/intro_test.go": "上游自省快照绑定 PostgreSQL 夹具，项目自省另验三库",
    "tests/query_pg_test.go": "上游 query_pg 套件限定 PostgreSQL，通用查询另验三库",
}

# Routing an entry to a separate test never grants it a SQL pass.
def review_notes(cases):
    index = Path(__file__).resolve().parents[2] / "docs/spec/v1-graphjin.md"
    notes = {}
    for line in index.read_text().splitlines():
        if not line.startswith(("| Test", "| Example_")):
            continue
        name, original, contract = map(str.strip, line.strip("|").split("|"))
        if name in notes or not original or not contract:
            raise ValueError(f"invalid independent review: {name}")
        notes[name] = f"单独核对：{original} → {contract}"
    if len(notes) != 57:
        raise ValueError(f"expected 57 independent reviews, got {len(notes)}")
    reviews = {}
    for case in cases:
        if case["scope"] != "inventory":
            continue
        source, function = case["source"], case["function"]
        name = source.removeprefix("tests/").removesuffix("_test.go")
        if function == "Example_multiDBQueryMongoDB":
            note = "排除：MongoDB 不在三库 SQL 方言内"
        elif name == "container_retry":
            note = "排除：上游测试容器镜像拉取和重试，不经过引擎"
        elif name == "dbint":
            note = "排除：TestMain 仅初始化上游测试环境"
        elif name.startswith(("bigquery", "clickhouse", "databricks", "hostedemu",
                              "mssql", "redshift", "snowflake")):
            note = f"排除：{name} 专属后端或模拟器不在三库内，共用查询语义仍需核对"
        else:
            if function not in notes:
                raise ValueError(f"missing independent review: {source}#{function}")
            note = notes.pop(function)
        reviews[source, function] = note
    if notes:
        raise ValueError(f"unknown independent reviews: {list(notes)}")
    return reviews


def declarations(report):
    # Pinned source, function, suite, document status and byte column for all 2,111 records.
    inventory = (report / "inventory.tsv").read_bytes()
    if hashlib.sha256(inventory).hexdigest() != "f28d384f73e953638d046fa03634426a5cc1491359be646e7fe3e4d89c829526":
        raise ValueError("inventory.tsv differs from the reviewed upstream coordinates")
    # Pin identities independently of the executor's filtering and observed results.
    with Path(__file__).with_name("baseline.tsv").open() as data:
        rows = list(csv.DictReader(data, delimiter="\t"))
    expected = {(r["source"], r["function"]) for r in rows}
    actual = (report / "upstream-tests.txt").read_text().splitlines()
    if len(expected) != 332 or len(rows) != 332 or Counter(actual) != Counter("#".join(k) for k in expected):
        raise ValueError("upstream declarations differ from baseline.tsv")
    return rows


def operation_groups(report):
    # Reuse the reviewed classification, including mixed operations and SDK cases.
    index = Path(__file__).resolve().parents[2] / "docs/graphjin-cases.md"
    groups = {}
    for section in index.read_text().split("\n## ")[1:]:
        for name in re.findall(r"· \[([^\]]+)\]\(https://github", section):
            if name in groups:
                raise ValueError(f"duplicate case in index: {name}")
            groups[name] = section.splitlines()[0]
    counts = Counter()
    with (report / "coverage.tsv").open() as data:
        for row in csv.DictReader(data, delimiter="\t"):
            if row["scope"] != "sql":
                continue
            group = groups.pop(row["function"])
            for db in DATABASES:
                for lane in LANES:
                    status = row[f"{db}_{lane}"]
                    if status != "not-applicable":
                        counts[group, db, lane, status] += 1
    if groups:
        raise ValueError(f"missing results for indexed cases: {list(groups)}")
    with (report / "groups.tsv").open("w") as data:
        writer = csv.writer(data, delimiter="\t", lineterminator="\n")
        writer.writerow(["group", "db", "lane", "status", "count"])
        for key, count in sorted(counts.items()):
            writer.writerow([*key, count])


def project_results(report):
    # Reviewed differences replace the oracle, never the actual response.
    contracts = {}
    with Path(__file__).with_name("contracts.tsv").open() as data:
        for rule in csv.DictReader(data, delimiter="\t"):
            name = rule["function"]
            if name in contracts or not all(rule.values()):
                raise ValueError(f"invalid project contract: {name}")
            contracts[name] = rule
    evidence = {}
    for db in DATABASES:
        path = report / f"contracts-{db}.json"
        evidence[db] = json.loads(path.read_text()) if path.exists() else {}
    counts = Counter()
    differences = Counter()
    with (
        (report / "coverage.tsv").open() as data,
        (report / "project.tsv").open("w") as out,
        (report / "contract-trace.tsv").open("w") as audit,
    ):
        trace = csv.writer(audit, delimiter="\t", lineterminator="\n")
        trace.writerow(["source", "function", "db", "original", "explicit", "project",
                        "upstream", "expected", "reason", "test"])
        writer = csv.writer(out, delimiter="\t", lineterminator="\n")
        writer.writerow(["db", "function", "explicit", "project", "test"])
        for row in csv.DictReader(data, delimiter="\t"):
            if row["scope"] != "sql":
                continue
            name = row["function"]
            rule = contracts.pop(name, None)
            for db in DATABASES:
                raw = row[f"{db}_explicit"]
                if raw == "not-applicable":
                    continue
                status, test = raw, ""
                if rule:
                    test = evidence[db].pop(name, "")
                    if test and test != f"TestReplay/{db}/{rule['test']}":
                        raise ValueError(f"unexpected project check: {db} {name} {test}")
                    status = "passed" if test else "not-run"
                    trace.writerow([row["source"], name, db, row[f"{db}_original"], raw,
                                    status, rule["upstream"], rule["project"], rule["reason"], test])
                if raw != "passed" or status != "passed":
                    reason = rule["reason"] if rule else "未登记差异"
                    differences[reason, db, raw, status] += 1
                writer.writerow([db, name, raw, status, test])
                counts[db, status] += 1
                counts[db, "total"] += 1
    if contracts or any(evidence.values()):
        raise ValueError(f"unmatched contracts or checks: {list(contracts)} {evidence}")
    with (report / "differences.tsv").open("w") as data:
        writer = csv.writer(data, delimiter="\t", lineterminator="\n")
        writer.writerow(["reason", "db", "explicit", "project", "count"])
        for key, count in sorted(differences.items()):
            writer.writerow([*key, count])
    for db in DATABASES:
        print(f"{db:9} project  {counts[db, 'passed']}/{counts[db, 'total']}")
    return all(counts[db, "passed"] == counts[db, "total"] == total
               for db, total in {"postgres": 202, "mysql": 162, "sqlite": 162}.items())


def summarize(report, require_all):
    cases = declarations(report)
    notes = review_notes(cases)
    observed = {}
    for db in DATABASES:
        with (report / f"assertions-{db}.tsv").open() as data:
            for row in csv.DictReader(data, delimiter="\t"):
                key = (db, row["lane"], row["function"])
                if row["db"] != db or key in observed:
                    raise ValueError(f"invalid or duplicate result {key}")
                observed[key] = row["status"]
    with (report / "adventureworks.tsv").open() as data:
        for row in csv.DictReader(data, delimiter="\t"):
            key = ("postgres", row["lane"], row["function"])
            if key in observed or not row["function"].startswith("TestAdventureWorks"):
                raise ValueError(f"unexpected AdventureWorks result {key}")
            observed[key] = row["status"]
    columns = ["source", "function", "scope", "note"]
    counts = {}
    for db in DATABASES:
        for lane in LANES:
            columns.append(f"{db}_{lane}")
            counts[db, lane] = [0, 0]
    with (report / "coverage.tsv").open("w") as f:
        writer = csv.writer(f, delimiter="\t", lineterminator="\n")
        writer.writerow(columns)
        for case in cases:
            source, function, kind = case["source"], case["function"], case["scope"]
            note = notes[source, function] if kind == "inventory" else POSTGRES_NOTES.get(source, "")
            row = [source, function, kind, note]
            for db in DATABASES:
                applies = kind == "sql" and (source not in PG_ONLY or db == "postgres")
                if applies != (case[f"{db}_original"] not in ("outside", "not-applicable")):
                    raise ValueError(f"database scope differs from baseline: {source} {function} {db}")
                for lane in LANES:
                    key = db, lane, function
                    if applies:
                        status = observed.pop(
                            key,
                            (
                                "fixture-gap"
                                if "AdventureWorks" in function
                                else "not-run"
                            ),
                        )
                        counts[db, lane][1] += 1
                        if status == "passed":
                            counts[db, lane][0] += 1
                    else:
                        status = "outside" if kind == "inventory" else "not-applicable"
                    row.append(status)
            writer.writerow(row)
    if observed:
        raise ValueError(f"results without inventory entries: {list(observed)[:5]}")
    operation_groups(report)
    for (db, lane), (passed, total) in counts.items():
        print(f"{db:9} {lane:8} {passed}/{total} ({passed/total:.1%})")
    complete = project_results(report)
    if require_all and not complete:
        raise SystemExit(1)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("report", type=Path)
    parser.add_argument("--require-all", action="store_true")
    args = parser.parse_args()
    summarize(args.report, args.require_all)
