#!/bin/sh
# Initialises the couchbase-dev container: one node, bucket "demo", scope
# "shop" with collection "orders". User datahelmsman / datahelmsman123.
set -e
H=${1:-localhost:28067}
A="-u datahelmsman:datahelmsman123"
until curl -sf "$H/ui/index.html" >/dev/null; do sleep 2; done
curl -s -X POST "$H/pools/default" -d memoryQuota=512 -d indexMemoryQuota=256 >/dev/null
curl -s -X POST "$H/node/controller/setupServices" -d services=kv,n1ql,index >/dev/null
curl -s -X POST "$H/settings/web" -d port=8091 -d username=datahelmsman -d password=datahelmsman123 >/dev/null
curl -s $A -X POST "$H/pools/default/buckets" -d name=demo -d ramQuota=256 -d bucketType=couchbase >/dev/null
sleep 10
curl -s $A -X POST "$H/pools/default/buckets/demo/scopes" -d name=shop >/dev/null
curl -s $A -X POST "$H/pools/default/buckets/demo/scopes/shop/collections" -d name=orders >/dev/null
echo "couchbase ready: couchbase://datahelmsman:datahelmsman123@localhost:28068"
