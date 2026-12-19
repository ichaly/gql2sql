#!/bin/sh
# 固定上游版本，在一次性容器和数据库副本中运行三库兼容性对照。
set -eu
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
module="$root/tests/graphjin"
report=${GRAPHJIN_REPORT:-"$root/tests/.cache/graphjin"}
mkdir -p "$report"
export GRAPHJIN_REPORT=$(cd "$report" && pwd)
work=$(mktemp -d)
pg=''
mysql=''
aw=''
cleanup() {
  if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
  if [ -n "$mysql" ]; then docker rm -fv "$mysql" >/dev/null; fi
  if [ -n "$aw" ]; then docker rm -fv "$aw" >/dev/null; fi
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
if [ -z "${GRAPHJIN_UPSTREAM:-}" ]; then
  GIT_LFS_SKIP_SMUDGE=1 git clone -q --depth=1 --branch v3.28.38 https://github.com/dosco/deeporg.git "$work/upstream"
  GRAPHJIN_UPSTREAM="$work/upstream"
fi
export GRAPHJIN_UPSTREAM=$(cd "$GRAPHJIN_UPSTREAM" && pwd)
test "$(git -C "$GRAPHJIN_UPSTREAM" rev-parse HEAD)" = 555f86664021dddbe0a325486127c8ff4c97d71e
test -z "$(git -C "$GRAPHJIN_UPSTREAM" status --porcelain)"
run_adventureworks() {
  aw=$(docker run -d -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1::5432 postgres:15-alpine)
  tries=0
  until docker exec "$aw" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; do
    tries=$((tries+1))
    [ "$tries" -lt 90 ] || { echo 'AdventureWorks 数据库未就绪' >&2; exit 1; }
    sleep 1
  done
  python3 adventureworks.py "$GRAPHJIN_UPSTREAM" "$work" "$GRAPHJIN_REPORT" "$aw" "$@"
  GRAPHJIN_TEST_ADVENTUREWORKS="postgres://postgres@$(docker port "$aw" 5432/tcp)/aw_rebuilt?sslmode=disable" \
    go test -count=1 -run '^TestAdventureWorksDiscovery$' .
}
export GOWORK=off
if [ "${1:-}" = "--adventureworks" ]; then
  shift
  cd "$module"
  python3 suite.py "$GRAPHJIN_UPSTREAM" "$work/original"
  run_adventureworks "$@"
  exit 0
fi
fixtures="$GRAPHJIN_UPSTREAM/tests"
pg=$(docker run -d --platform linux/amd64 -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1::5432 postgis/postgis:12-3.3)
mysql=$(docker run -d -e MYSQL_ALLOW_EMPTY_PASSWORD=yes -e MYSQL_DATABASE=db -p 127.0.0.1::3306 mysql:8.4.2)
printf '%s\n' "$pg" > "$work/pg.id"
printf '%s\n' "$mysql" > "$work/mysql.id"
tries=0
until docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 &&
      docker exec "$mysql" mysql -h127.0.0.1 -uroot db -e 'SELECT 1' >/dev/null 2>&1; do
  tries=$((tries+1))
  [ "$tries" -lt 120 ] || { echo '临时数据库未就绪' >&2; exit 1; }
  sleep 1
done
docker exec -i "$pg" psql -U postgres -v ON_ERROR_STOP=1 -q < "$fixtures/postgres.sql"
docker exec "$pg" createdb -U postgres graphjin_seed
docker exec -i "$pg" psql -U postgres -d graphjin_seed -v ON_ERROR_STOP=1 -q < "$fixtures/postgres.sql"
# 仅在独立副本中为七个已审阅的只读函数声明稳定性。上游断言仍用原库。
docker exec "$pg" createdb -U postgres -T graphjin_seed graphjin_functions
docker exec -i "$pg" psql -U postgres -d graphjin_functions -v ON_ERROR_STOP=1 -q <<'SQL'
ALTER FUNCTION get_oldest_users(integer,text) STABLE;
ALTER FUNCTION get_oldest5_products() STABLE;
ALTER FUNCTION get_product(bigint) STABLE;
ALTER FUNCTION get_users_up_to(bigint) STABLE;
ALTER FUNCTION get_products_up_to(bigint) STABLE;
ALTER FUNCTION get_user_row(bigint) STABLE;
ALTER FUNCTION process_user_data(bigint,jsonb) STABLE;
SQL
export GRAPHJIN_TEST_FUNCTIONS="postgres://postgres@$(docker port "$pg" 5432/tcp)/graphjin_functions?sslmode=disable"
docker exec -i "$mysql" mysql -uroot db < "$fixtures/mysql.sql"
sqlite3 -bail "$work/seed.sqlite" < "$fixtures/sqlite.sql"
export GRAPHJIN_TEST_POSTGRES="postgres://postgres@$(docker port "$pg" 5432/tcp)/postgres?sslmode=disable"
export GRAPHJIN_TEST_MYSQL="root@tcp($(docker port "$mysql" 3306/tcp))/db?parseTime=true"
export GRAPHJIN_TEST_SQLITE="$work/seed.sqlite"
cd "$module"
go test -tags sqlite_fts5 -count=1 .
python3 suite.py "$GRAPHJIN_UPSTREAM" "$work/original"
for dialect in sqlite postgres mysql; do
  python3 assertions.py "$GRAPHJIN_UPSTREAM" "$work" "$GRAPHJIN_REPORT" "$dialect"
done
run_adventureworks
python3 coverage.py "$GRAPHJIN_REPORT" "$@"
