#!/bin/sh
# 复用三库测试脚本创建的隔离容器。独立运行时只使用临时 SQLite。
set -eu
cd "$(dirname "$0")/../cms"
pnpm install --frozen-lockfile
pnpm build
node --test tests/search.mjs tests/contract.mjs
(cd .. && go test -tags graphql_client -race -count=1 -run "^(TestWatch(History|ActionReview|FlowReview|Snooze)|TestSpecification|TestGuideClient|TestWriteGuideClient|TestProductGuideClient|TestProjectionGuideClient|TestGraphQLClient|TestFileClient|TestCMSClient|TestServicesClient)$" .)
(cd .. && go test -tags graphql_client,sqlite_fts5 -race -count=1 -run '^(TestPolygon|TestMultiColumnSearch)$' .)
if [ -n "${GQL2SQL_TEST_POSTGRES:-}" ]; then
  (cd .. && go test -tags graphql_client -race -count=1 -run '^Test(FunctionResult|SingleColumnFunction)$/^pgx$' .)
fi
(cd ../extensions/console && go test -tags graphql_client -race -count=1 -run "^TestManagementClient$" .)
(cd ../extensions/gateway && go test -tags graphql_client,sqlite_fts5 -race -count=1 -run "^Test(GatewayClient|JoinedCollection|JoinedSearch|Subgraph|MultiDBDashboard|ServiceMutations)$" .)
(cd ../extensions/openapi && go test -tags graphql_client -race -count=1 -run "^TestOpenAPIClient$" .)
(cd ../extensions/migrate && go test -tags graphql_client -race -count=1 -run "^TestMigrationClient$" .)
pnpm exec playwright install chromium
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
CMS_TEST_DB="$work/demo.db" CMS_TEST_DRIVER='' pnpm test
if [ "$#" -eq 2 ]; then
 suite='^Test(Registry.*|OperationModule.*|FlowPath|StockWatch|StockRule|HeldFlow|ReviewInbox|PanelLayout|FolderBatch|StorageQuota|ObjectSweep|AssetReplace|AccountLanguage|Registration|Invitation|RoleRestrictions|RoleHierarchy|Policies|RestrictionBatch|ActivityIdentity|ActivityChanges|ActivityMembership|ActivityProductCascade|ActivityTagCascade|ActivityTagRace|ActivityExternalTags)$'
 docker exec "$1" createdb -U postgres cms_e2e
 docker exec "$2" mysql -uroot -e 'CREATE DATABASE cms_e2e CHARACTER SET utf8mb4'
 dsn="postgres://postgres@$(docker port "$1" 5432/tcp)/cms_e2e?sslmode=disable"
 CMS_TEST_DRIVER=pgx CMS_CONTAINER="$1" GQL2SQL_TEST_POSTGRES="$dsn" pnpm test
 (cd ../examples/cms && CMS_QUOTA_TEST_DRIVER=pgx CMS_QUOTA_TEST_DSN="$dsn" go test -race -count=1 -run "$suite" .)
 dsn="root@tcp($(docker port "$2" 3306/tcp))/cms_e2e"
 CMS_TEST_DRIVER=mysql CMS_CONTAINER="$2" GQL2SQL_TEST_MYSQL="$dsn" pnpm test
 (cd ../examples/cms && CMS_QUOTA_TEST_DRIVER=mysql CMS_QUOTA_TEST_DSN="$dsn" go test -race -count=1 -run "$suite" .)
fi
