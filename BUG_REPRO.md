# 复现说明

## Bug 是什么
服务端删除应用环境后，Go SDK 仍然从本地缓存返回删除前的配置值。

## 如何触发
先读取配置让 SDK 建立本地缓存，再从服务端删除整个应用环境，最后通过同一个 SDK 读取原配置。

## 根因
`internal/manager/config_manager.go` 发送删除通知后，`internal/notify/longpoll.go` 没有清楚区分删除事件；`internal/client/sdk.go` 把删除后的 404 当成暂时网络错误，并继续回退到过期缓存，因此删除值仍然可读。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestSDKCacheIsInvalidatedAfterBundleDeletion$'
```

## 错误信息
修复前删除后的旧缓存仍被 SDK 返回。

## 错误堆栈
```text
=== RUN   TestSDKCacheIsInvalidatedAfterBundleDeletion
    contract_test.go:66: deleted bundle remained readable from the SDK cache
--- FAIL: TestSDKCacheIsInvalidatedAfterBundleDeletion (2.02s)
FAIL
```

## 修复后
SDK 能识别删除通知并清理对应 bundle 缓存；服务端明确返回不存在时不再回退到旧值。
