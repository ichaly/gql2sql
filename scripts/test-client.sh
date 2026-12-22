#!/bin/sh
# 用独立标准客户端检查商品示例、引擎和扩展的真实自省及操作。
set -eu
cd "$(dirname "$0")/../tests"
pnpm install --frozen-lockfile
node --test client/contract.mjs
go -C ../extensions/dbhooks test -tags graphql_client -race -count=1 -run "^TestHooksClient$" .
go -C ../examples/modules test -tags graphql_client -race -count=1 -run '^TestModulesClient$' .
(cd .. && go test -tags graphql_client -race -count=1 -run "^(TestWatch(History|ActionReview|FlowReview|Snooze)|TestSpecification|TestAggregateExpression|TestScalarExpression|TestNestedJSONMember|TestWindowFields|TestWindowArguments|TestPatternComparison|TestRelationMatch|TestResourceFieldTypes|TestResourceWithoutSortableColumns|TestGuideClient|TestWriteGuideClient|TestProductGuideClient|TestProjectionGuideClient|TestGraphQLClient|TestFileClient|TestCMSClient|TestServicesClient|TestPolygon|TestSQLitePoint|TestMultiColumnSearch)$" .)
if [ -n "${GQL2SQL_TEST_POSTGRES:-}" ]; then
  (cd .. && go test -tags graphql_client -race -count=1 -run '^Test(FunctionResult|SingleColumnFunction)$/^pgx$' .)
fi
(cd ../extensions/console && go test -tags graphql_client -race -count=1 -run "^TestManagementClient$" .)
(cd ../extensions/gateway && go test -tags graphql_client -race -count=1 -run "^Test(GatewayClient|JoinedCollection|JoinedSearch|Subgraph|MultiDBDashboard|ServiceMutations)$" .)
(cd ../extensions/openapi && go test -tags graphql_client -race -count=1 -run "^TestOpenAPIClient$" .)
(cd ../extensions/migrate && go test -tags graphql_client -race -count=1 -run "^TestMigrationClient$" .)
