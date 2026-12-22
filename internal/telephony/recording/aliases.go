package recording

import (
	"github.com/sjlit/opencc/internal/telephony/runtime"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	CallManager   = runtime.Manager
	Call          = runtime.Call
	CallKey       = types.CallKey
	LegKey        = types.LegKey
	CallInfo      = types.CallInfo
	LegInfo       = types.LegInfo
	CallEventSink = types.CallEventSink
)
