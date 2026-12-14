#!/bin/sh
# 独立扩展库，避免影响三库基准和默认 PostgreSQL 测试。
set -eu
pg=$(docker run -d --platform linux/amd64 -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1::5432 postgis/postgis:18-3.6)
trap 'docker rm -fv "$pg" >/dev/null' EXIT
trap 'exit 130' INT TERM
tries=0
until docker exec "$pg" psql -h 127.0.0.1 -U postgres -Atc 'SELECT postgis_version()' >/dev/null 2>&1; do
  tries=$((tries+1))
  [ "$tries" -lt 90 ] || { echo 'PostGIS 未就绪' >&2; exit 1; }
  sleep 1
done
port=$(docker port "$pg" 5432/tcp)
export GQL2SQL_TEST_POSTGRES="postgres://postgres@$port/postgres?sslmode=disable"
GQL2SQL_POSTGIS=1 go test -race -count=1 -run '^TestSpecification$/^pgx$/^G01$' -v .
