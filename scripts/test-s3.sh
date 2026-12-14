#!/bin/sh
# Isolated S3 service. Never forward the caller's bucket or credentials.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
pid=''
cleanup() {
  if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || :; wait "$pid" || :; fi
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
CMS_S3_ACCESS_KEY=$(openssl rand -hex 12)
CMS_S3_SECRET_KEY=$(openssl rand -hex 24)
export CMS_S3_ACCESS_KEY CMS_S3_SECRET_KEY
export CMS_S3_REGION=us-east-1 CMS_S3_BUCKET=media-test
export CMS_TEST_BUCKET_DIR="$work/store/$CMS_S3_BUCKET"
mkdir -p "$CMS_TEST_BUCKET_DIR"
port=$(node -e "const s=require('net').createServer();s.listen(0,'127.0.0.1',()=>{console.log(s.address().port);s.close()})")
export CMS_S3_ENDPOINT="http://127.0.0.1:$port"
ROOT_ACCESS_KEY_ID="$CMS_S3_ACCESS_KEY" ROOT_SECRET_ACCESS_KEY="$CMS_S3_SECRET_KEY" versitygw --port "127.0.0.1:$port" posix "$work/store" >"$work/server.log" 2>&1 &
pid=$!
tries=0
until curl -s -o /dev/null "$CMS_S3_ENDPOINT/"; do
  tries=$((tries+1))
  if ! kill -0 "$pid" || [ "$tries" -gt 50 ]; then echo 'S3 测试服务未就绪' >&2; exit 1; fi
  sleep 0.2
done
GQL2SQL_CMS_E2E=1 sh scripts/test.sh
