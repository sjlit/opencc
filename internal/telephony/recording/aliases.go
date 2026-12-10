package recording

import (
	"github.com/sjlit/opencc/internal/telephony/call"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	CallManager   = call.Manager
	Call          = call.Call
	CallKey       = types.CallKey
	LegKey        = types.LegKey
	CallInfo      = types.CallInfo
	LegInfo       = types.LegInfo
	CallEventSink = types.CallEventSink
)
