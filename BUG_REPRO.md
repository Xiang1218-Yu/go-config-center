# 复现说明

## Bug 是什么
只授权生产环境的应用令牌可以访问同一应用的测试环境，权限边界在不同接口入口下表现不一致。

## 如何触发
创建带有应用和环境范围的令牌，再使用该令牌访问同一应用的另一个环境，分别验证路径参数和请求体入口。

## 根因
`internal/auth/token.go` 在同时存在应用范围和环境范围时错误放宽了环境判断；`internal/api/middleware.go` 和 `internal/api/handler.go` 又把实际环境替换成空值后进行授权检查，导致令牌主体没有按请求环境校验。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestScopedSubjectCannotCrossEnvironmentBoundary$'
```

## 错误信息
修复前受限令牌跨环境访问成功。

## 错误堆栈
```text
=== RUN   TestScopedSubjectCannotCrossEnvironmentBoundary
    contract_test.go:19: subject crossed the environment scope
--- FAIL: TestScopedSubjectCannotCrossEnvironmentBoundary (0.00s)
FAIL
```

## 诊断结论
问题来自令牌范围、路径中间件和请求体授权检查没有共享同一环境语义，诊断完成且生产代码保持未修改。
