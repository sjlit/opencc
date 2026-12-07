package telephony

import "context"

type OriginateRequest struct {
	Domain   string
	Caller   string
	Callee   string
	Context  string
	Timeout  int
	CallerID string
	Vars     map[string]string
}

type TransferTarget struct {
	Type   string // user / queue
	Target string
}

// CallService 是阶段 2 呼叫控制 API 的领域接口。
type CallService interface {
	Originate(ctx context.Context, req OriginateRequest) (string, error)
	Hangup(ctx context.Context, callID, cause string) error
	Transfer(ctx context.Context, callID string, target TransferTarget) error
	Hold(ctx context.Context, callID string) error
	Unhold(ctx context.Context, callID string) error
	Mute(ctx context.Context, callID string) error
	Unmute(ctx context.Context, callID string) error
}
