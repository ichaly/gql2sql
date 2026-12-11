"""Build a temporary Go test package retaining the upstream example and test bodies."""

import re
import shutil
import subprocess
import sys
from pathlib import Path

NO_OUTPUT = {
    "Example_insertInlineWithValidation",
    "Example_queryFunctionWithJsonbParam",
}
HERE = Path(__file__).resolve().parent
FILES = """query query_pg insert update subs array geo composite_fk composite_pk
analytics_mode analytics_mode_partition multi_operator_filter json_key_order role_union
readonly limit_variable where_in_text cursor_page_read source_grants intro bigquery_skip""".split()


def build(upstream, dest):
    dest.mkdir(parents=True,exist_ok=True)
    for p in [*HERE.glob("*_test.go"), HERE / "go.mod", HERE / "go.sum"]:
        shutil.copyfile(p, dest / p.name)
    subprocess.run(
        [
            "go",
            "mod",
            "edit",
            "-replace=gitee.com/ichaly/gql2sql=" + str(HERE.parents[1]),
        ],
        cwd=dest,
        check=True,
    )
    # Go does not run examples without an Output comment. Invoke their original
    # bodies too, while the reporter keeps them out of the pass count.
    wrappers = ["package graphjintest", 'import "testing"']
    for name in sorted(NO_OUTPUT):
        wrappers.append(f"func TestObserved{name}(t *testing.T) {{ {name}() }}")
    (dest / "up_observed_test.go").write_text("\n".join(wrappers) + "\n")
    tests = upstream / "tests"
    for name in FILES:
        source = (tests / (name + "_test.go")).read_text()
        source = source.replace("package tests_test", "package graphjintest")
        source = source.replace("core.NewGraphJin(", "newCandidate(").replace(
            "*core.GraphJin", "*candidate"
        )
        (dest / ("up_" + name + "_test.go")).write_text(source)
    # The discovery-manager assertion is a service API test. The other 22
    # business queries and all their SQL ground truth run verbatim.
    source = (tests / "adventureworks_test.go").read_text()
    source = re.sub(
        r"^func TestAdventureWorksDiscovery\(.*?^}\n", "", source, flags=re.M | re.S
    )
    source = source.replace('"github.com/dosco/graphjin/serv/v3"', "")
    source = source.replace("package tests_test", "package graphjintest")
    source = source.replace("core.NewGraphJin(", "newCandidate(").replace(
        "*core.GraphJin", "*candidate"
    )
    (dest / "up_adventureworks_test.go").write_text(
        source + '\nconst dbParam = "adventureworks"\n'
    )
    source = (tests / "core_test.go").read_text()
    # Pull complete functions from this mixed SDK/configuration test file.
    core = re.findall(
        r"^func (?:TestConfigReuse|TestAPQ|TestParallelRuns|TestAllowList|TestAllowListWithNamespace|TestEnableSchema)\(.*?^}",
        source,
        re.M | re.S,
    )
    assert len(core) == 6
    header = 'package graphjintest\nimport ("context";"fmt";"testing";"os";"time";"github.com/dosco/graphjin/core/v3";"github.com/stretchr/testify/assert";"github.com/stretchr/testify/require";"golang.org/x/sync/errgroup")\n'
    (dest / "up_core_test.go").write_text(
        header + "\n".join(core).replace("core.NewGraphJin(", "newCandidate(")
    )
    source = (tests / "dbint_test.go").read_text()
    (dest / "up_helpers_test.go").write_text(
        'package graphjintest\nimport("encoding/json";"fmt";"regexp";"strings";"testing";"github.com/dosco/graphjin/core/v3")\n'
        + source[source.index("func newConfig(") :]
    )
    subprocess.run(
        [
            "go",
            "test",
            "-mod=mod",
            "-tags",
            "sqlite_fts5",
            "-c",
            "-o",
            str(dest / "suite"),
        ],
        cwd=dest,
        check=True,
    )


if __name__ == "__main__":
    build(Path(sys.argv[1]), Path(sys.argv[2]))
