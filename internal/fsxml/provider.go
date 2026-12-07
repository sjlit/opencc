package fsxml

import "context"

// Provider 将配置转换成 FreeSWITCH XML。阶段 1 使用 stub，阶段 4 接 MySQL。
type Provider interface {
	Directory(ctx context.Context, domain, user string) ([]byte, error)
	Dialplan(ctx context.Context, params map[string]string) ([]byte, error)
}
