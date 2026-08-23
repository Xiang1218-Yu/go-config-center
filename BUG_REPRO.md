# 复现说明

## Bug 是什么
配置发布成功后，已经建立监听的 Go SDK 没有刷新本地缓存，业务读取会继续得到旧配置。

## 如何触发
先启动 SDK 监听，再通过配置中心发布新值，随后读取同一个配置。监听请求能够收到响应，但缓存没有按变更通知更新。

## 根因
`internal/notify/hub.go` 的发布事件没有正确设置变更标记，`internal/notify/longpoll.go` 又通过冲突的 JSON 字段生成响应，导致客户端无法识别有效变更。`internal/client/sdk.go` 仅在版本大于零时刷新，也会漏掉部分合法事件。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestSDKWatchRefreshesCacheAfterPublish$'
```

## 错误信息
修复前监听刷新测试超时，说明发布后的新值没有进入 SDK 本地缓存。

## 错误堆栈
```text
=== RUN   TestSDKWatchRefreshesCacheAfterPublish
    contract_test.go:58: condition was not met before timeout
--- FAIL: TestSDKWatchRefreshesCacheAfterPublish (2.01s)
FAIL
```

## 修复后
变更事件能够被长轮询响应正确传递，SDK 收到发布通知后会重新读取并更新本地缓存。
