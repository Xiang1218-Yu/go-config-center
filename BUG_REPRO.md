# 复现说明

## Bug 是什么
批量读取部分配置后，当前配置集合和历史版本会被意外改变，未请求的配置可能消失。

## 如何触发
先保存并发布包含多个配置项的 bundle，再调用批量读取接口只请求其中一部分，最后分别读取当前 bundle 和历史版本。

## 根因
`internal/storage/memory.go` 的 bundle 克隆只复制了外层结构，没有复制 `Configs` map；`internal/manager/config_manager.go` 的批量读取直接在存储返回的 map 上删除未请求键；`internal/manager/version.go` 的历史快照也复用了同一 map。读路径因此修改了当前状态和历史状态。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestBatchReadDoesNotMutateCurrentOrHistory$'
```

## 错误信息
修复前批量读取会改变当前配置集合。

## 错误堆栈
```text
=== RUN   TestBatchReadDoesNotMutateCurrentOrHistory
    contract_test.go:41: batch read changed current state: map[string]types.ConfigValue{"alpha":types.ConfigValue{Key:"alpha", Value:"alpha", Format:"properties", Version:1}}
--- FAIL: TestBatchReadDoesNotMutateCurrentOrHistory (0.00s)
FAIL
```

## 诊断结论
该问题属于跨层对象共享导致的读操作副作用，诊断结果已记录，生产代码保持未修改。
