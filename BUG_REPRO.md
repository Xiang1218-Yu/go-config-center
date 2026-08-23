# 复现说明

## Bug 是什么
大量监听请求同时发布通知和取消订阅时，订阅通道存在竞态，可能出现数据竞争和通道关闭相关崩溃。

## 如何触发
并发启动发布循环和取消订阅循环，让发布线程与订阅关闭线程同时操作同一个 subscriber channel。

## 根因
`internal/notify/hub.go` 在持有订阅集合锁时直接向 subscriber 投递或关闭通道，`internal/notify/subscriber.go` 没有协调发送和关闭的生命周期，`internal/notify/longpoll.go` 又在请求结束时触发取消。发送方和关闭方因此可能同时访问同一 channel。

## 运行指令
```bash
go test -v -race -count=20 ./internal/v6verify -run '^TestConcurrentPublishAndUnsubscribe$'
```

## 错误信息
修复前并发校验报告数据竞争。

## 错误堆栈
```text
WARNING: DATA RACE
Write at ... internal/notify.(*Subscriber).done()
Previous read at ... internal/notify.(*Subscriber).deliver()
--- FAIL: TestConcurrentPublishAndUnsubscribe
testing.go:1712: race detected during execution of test
```

## 诊断结论
根因是订阅 channel 的发送与关闭缺少统一生命周期协调，诊断完成且生产代码保持未修改。
