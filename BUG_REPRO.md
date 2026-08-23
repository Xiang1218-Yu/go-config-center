# 复现说明

## Bug 是什么
状态文件损坏后，服务没有报告恢复失败，而是继续以空状态启动，历史配置和令牌会从运行中的服务中消失。

## 如何触发
写入一份截断或非法 JSON 的状态文件，再启动服务并观察状态恢复结果。

## 根因
`internal/utils/file.go` 在 JSON 解码失败时返回 nil，吞掉了损坏文件错误；`internal/storage/disk.go` 将加载失败转换为空快照，`internal/server/server.go` 继续启动并清空内存状态。错误没有沿启动链路传播到调用方。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestCorruptStateSnapshotIsReported$'
```

## 错误信息
修复前损坏状态文件被静默接受。

## 错误堆栈
```text
=== RUN   TestCorruptStateSnapshotIsReported
    contract_test.go:24: corrupt state snapshot was silently accepted
--- FAIL: TestCorruptStateSnapshotIsReported (0.00s)
FAIL
```

## 诊断结论
问题是文件解码错误在存储恢复和服务启动层被吞掉，诊断完成且生产代码保持未修改。
