# 复现说明

## Bug 是什么
管理员查询令牌列表时，响应直接返回了仍可用于接口认证的完整凭据。

## 如何触发
创建一个 API 令牌，再使用管理员接口查询令牌列表并检查返回 JSON 中的 token 字段。

## 根因
`pkg/types/types.go` 的公开 token 视图没有屏蔽原始凭据，`internal/auth/audit.go` 也使用了可逆的展示逻辑。管理列表序列化时因此把内部 token 原样带入响应。

## 运行指令
```bash
go test -v -count=1 ./internal/v6verify -run '^TestTokenListDoesNotExposeUsableCredentials$'
```

## 错误信息
修复前令牌列表暴露了原始凭据。

## 错误堆栈
```text
=== RUN   TestTokenListDoesNotExposeUsableCredentials
    contract_test.go:32: token list exposed the raw credential: [{"token":"3a6934ad461d86572f623e6c13e3b747e226f898673d6","app_id":"demo","env":"prod"}]
--- FAIL: TestTokenListDoesNotExposeUsableCredentials (0.00s)
FAIL
```

## 修复后
管理列表只返回不可直接认证的脱敏凭据，完整 token 不再通过列表接口公开。
