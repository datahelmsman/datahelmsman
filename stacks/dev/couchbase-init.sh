#!/bin/sh
# Initialises the couchbase-dev container: one node, bucket "demo", scope
# "shop" with collection "orders" and its primary index. User datahelmsman / datahelmsman123.
set -e
H=${1:-localhost:28067}
A="-u datahelmsman:datahelmsman123"
until curl -sf "$H/ui/index.html" >/dev/null; do sleep 2; done
curl -s -X POST "$H/pools/default" -d memoryQuota=512 -d indexMemoryQuota=256 >/dev/null
curl -s -X POST "$H/node/controller/setupServices" -d services=kv,n1ql,index >/dev/null
curl -s -X POST $A "$H/settings/indexes" -d storageMode=forestdb >/dev/null 2>&1 || true
curl -s -X POST "$H/settings/web" -d port=8091 -d username=datahelmsman -d password=datahelmsman123 >/dev/null
curl -s $A -X POST "$H/pools/default/buckets" -d name=demo -d ramQuota=256 -d bucketType=couchbase >/dev/null
sleep 10
curl -s $A -X POST "$H/pools/default/buckets/demo/scopes" -d name=shop >/dev/null
curl -s $A -X POST "$H/pools/default/buckets/demo/scopes/shop/collections" -d name=orders >/dev/null
# Without an index the server scans sequentially, which can miss recent writes.
sleep 10
curl -s $A "${H%:*}:28068/query/service" --data-urlencode 'statement=CREATE PRIMARY INDEX IF NOT EXISTS ON demo.shop.orders' >/dev/null
echo "couchbase ready: couchbase://datahelmsman:datahelmsman123@localhost:28068"
