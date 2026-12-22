#!/bin/sh
# 三个数据库都使用临时存储。宿主机只绑定回环地址。
set -eu
# 只检查生产依赖。组合测试可以同时导入两个适配器。
check_dependencies() {
  deps=$(go -C "$1" list -deps "$2")
  if printf '%s\n' "$deps" | grep -E "$3"; then
    echo "上列依赖越过 $1/$2 的模块边界" >&2
    exit 1
  fi
}
check_dependencies . . '^(gitee.com/ichaly/gql2sql/extensions/|gorm.io/)'
check_dependencies extensions/dbhooks . '^(gitee.com/ichaly/gql2sql$|gorm.io/)'
check_dependencies extensions/dbhooks ./gorm '^gitee.com/ichaly/gql2sql$'
check_dependencies extensions/dbhooks ./gql2sql '^gorm.io/'
(cd extensions/console/ui && pnpm install --frozen-lockfile && pnpm build)
pg=''
mysql=''
redis=''
cleanup() {
  if [ -n "$redis" ]; then docker rm -fv "$redis" >/dev/null; fi
  if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
  if [ -n "$mysql" ]; then docker rm -fv "$mysql" >/dev/null; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM
redis=$(docker run -d -p 127.0.0.1::6379 redis:alpine redis-server --save '' --appendonly no)
export GQL2SQL_TEST_REDIS="$(docker port "$redis" 6379/tcp)"
pg=$(docker run -d -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1::5432 postgres:18-alpine)
mysql=$(docker run -d -e MYSQL_ALLOW_EMPTY_PASSWORD=yes -e MYSQL_DATABASE=engine -p 127.0.0.1::3306 mysql:8.4.2 --max-allowed-packet=128M)
tries=0
until docker exec "$redis" redis-cli ping 2>/dev/null | grep -q PONG &&
      docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 &&
      docker exec "$mysql" mysql -h127.0.0.1 -uroot engine -e 'SELECT 1' >/dev/null 2>&1; do
  tries=$((tries+1))
  [ "$tries" -lt 90 ] || { echo '测试数据库未就绪' >&2; exit 1; }
  sleep 1
done
pgport=$(docker port "$pg" 5432/tcp)
myport=$(docker port "$mysql" 3306/tcp)
export GQL2SQL_TEST_POSTGRES="postgres://postgres@$pgport/postgres?sslmode=disable"
export GQL2SQL_TEST_MYSQL="root@tcp($myport)/engine"
if [ "${GQL2SQL_CMS_E2E:-}" = "1" ]; then ./scripts/test-cms.sh "$pg" "$mysql"; fi
soak_duration=${GQL2SQL_SOAK:-}
unset GQL2SQL_SOAK
# 引擎与控制台共用临时库，避免并发建删表改变另一个包的目录快照。
go test -p 1 -race -count=1 ./...
(
  cd extensions/console
  go test -race -count=1 ./...
  go vet ./...
  go build ./...
  go test -run '^$' -bench . -benchmem ./...
)
for host in examples/console examples/modules; do
  go -C "$host" test -race ./...
  go -C "$host" vet ./...
  go -C "$host" build -o /dev/null .
done
(
  cd tests/graphjin
  go test -race -count=1 -run "^Test(WorkspaceComposition|OpenAPIWrites|HookClock)$" .
)
for module in cache dbhooks trigger migrate; do
  go -C "extensions/$module" test -race -count=1 ./...
  go -C "extensions/$module" vet ./...
  go -C "extensions/$module" build ./...
done
(
  cd extensions/openapi
  go test -race -count=1 ./...
  go vet ./...
  go build ./...
  go test -run '^$' -bench . -benchmem ./...
)
(
  cd examples/cms
  go test -race -count=1 ./...
  go vet ./...
  go build -o /dev/null .
  go test -run '^$' -bench . -benchmem ./...
)
if [ -n "$soak_duration" ]; then
  GQL2SQL_SOAK="$soak_duration" go test -run "^TestPostgresSoak$" -v -count=1 .
fi
go vet ./...
go build ./...
go test -run '^$' -bench . -benchmem ./...
git diff --check
(
  cd extensions/gateway
  go test -race -count=1 ./...
  go vet ./...
  go build ./...
  go test -run '^$' -bench . -benchmem ./...
)
