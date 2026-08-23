# 复现说明

## Bug 是什么
配置连续发布后，当前版本、历史版本和指定版本读取结果中的版本元数据彼此不一致。

## 如何触发
先发布同一配置的多个版本，再读取当前值、历史版本和指定版本，并比较返回的版本号与配置条目版本。

## 根因
`internal/manager/config_manager.go` 在发布时把历史快照保存成旧版本号，并且没有同步更新条目版本；`internal/manager/version.go` 生成快照时继续使用旧的 bundle 版本。`internal/api/handler.go` 还直接返回请求参数中的版本号，掩盖了实际读取快照的版本。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestPublishKeepsVersionMetadataConsistent$'
```

## 错误信息
修复前读取刚发布的历史版本时找不到对应快照。

## 错误堆栈
```text
=== RUN   TestPublishKeepsVersionMetadataConsistent
    contract_test.go:26: read version 1: not found
--- FAIL: TestPublishKeepsVersionMetadataConsistent (0.00s)
FAIL
```

## 修复后
发布快照、当前 bundle、配置条目和 API 返回的版本号保持一致，指定版本读取能够命中对应历史快照。
