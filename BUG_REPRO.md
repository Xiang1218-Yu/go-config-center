# 复现说明

## Bug 是什么
把定时持久化间隔设置为零后，服务启动的后台保存循环会直接崩溃，服务无法稳定运行。

## 如何触发
创建持久化存储并将保存间隔设置为零，再启动保存循环并等待服务完成初始化。

## 根因
`config/config.go` 将零间隔传入运行时，`internal/server/server.go` 把它转换为零时长并启动磁盘保存器，`internal/storage/disk.go` 无条件调用 `time.NewTicker`。Go 运行时禁止使用非正间隔创建 ticker，因此后台 goroutine 发生 panic。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestZeroPersistenceIntervalDoesNotCrash$'
```

## 错误信息
修复前服务启动后很快退出并产生非正 ticker 间隔异常。

## 错误堆栈
```text
panic: non-positive interval for NewTicker
goroutine 8 [running]:
time.NewTicker(...)
internal/storage.(*DiskStore).loop(...)
internal/storage.(*DiskStore).Start(...)
--- FAIL: TestZeroPersistenceIntervalDoesNotCrash
```

## 修复后
零间隔表示关闭周期保存，保存循环不再创建 ticker；服务仍可启动、关闭和执行最终持久化。
