package ivr

// RegisterBuiltins registers every builtin flow node kind explicitly.
func RegisterBuiltins(r *Registry) {
	registerAssignment(r)
	registerCondition(r)
	registerExpression(r)
	registerHangup(r)
	registerInput(r)
	registerPlayback(r)
	registerQueue(r)
	registerReturn(r)
	registerSchedule(r)
	registerSleep(r)
	registerSpeak(r)
	registerSubflow(r)
	registerSwitch(r)
	registerTransfer(r)
	registerWaitBridgeEnd(r)
}
