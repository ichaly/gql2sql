"""Join every named upstream integration function with the two execution lanes."""

import argparse
import csv
from pathlib import Path

from assertions import OUTSIDE, PG_ONLY, REVIEW
from suite import FILES

DATABASES = ("postgres", "mysql", "sqlite")
LANES = ("original", "explicit")
SQL_FILES = {"tests/" + name + "_test.go" for name in FILES}
SDK_CASES = {
    "TestAPQ",
    "TestConfigReuse",
    "TestParallelRuns",
    "TestAllowList",
    "TestAllowListWithNamespace",
    "TestEnableSchema",
}


def scope(source, function):
    if OUTSIDE.search(function) or REVIEW.search(function):
        return "inventory", "other backend, external integration or separate review"
    if source in SQL_FILES or function in SDK_CASES:
        return "sql", ""
    if source == "tests/adventureworks_test.go":
        if function in ("TestAdventureWorksDiscovery", "TestAdventureWorksSetup"):
            return "inventory", "service metadata or database setup"
        return (
            "sql",
            "upstream DDL with public AdventureWorks sample and direct SQL assertions; see adventureworks.tsv",
        )
    if source == "tests/multidb_test.go":
        return "inventory", "cross-source workflow"
    return "inventory", "SDK, server tooling, external backend or infrastructure"


def summarize(report, require_all):
    names = [
        line.split("#")
        for line in (report / "upstream-tests.txt").read_text().splitlines()
    ]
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
        for source, function in sorted(names):
            kind, note = scope(source, function)
            row = [source, function, kind, note]
            for db in DATABASES:
                applies = kind == "sql" and (source not in PG_ONLY or db == "postgres")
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
    for (db, lane), (passed, total) in counts.items():
        print(f"{db:9} {lane:8} {passed}/{total} ({passed/total:.1%})")
    # The original spelling has known conflicts with GraphQL introspection.
    # The compatibility goal is semantic coverage after explicit rewrites.
    if require_all and any(
        counts[db, "explicit"][0] != counts[db, "explicit"][1] for db in DATABASES
    ):
        raise SystemExit(1)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("report", type=Path)
    parser.add_argument("--require-all", action="store_true")
    args = parser.parse_args()
    summarize(args.report, args.require_all)
